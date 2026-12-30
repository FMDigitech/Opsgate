package httpserver

// Console grafica (VNC) di una VM o di un container Proxmox, nel browser. Come il terminale web è una shell senza filtro,
// quindi solo per gli admin; nell'audit finiscono richiesta, apertura e chiusura, non quello che si digita.
// Due passi: POST apre il proxy VNC su Proxmox e restituisce un id monouso (60 s) più la password VNC; poi il browser
// apre il WebSocket con quell'id e OpsGate fa da ponte verso Proxmox (certificato fissato, token delle operazioni).

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/pve"
	"github.com/FMDigitech/opsgate/internal/users"
	"github.com/coder/websocket"
)

type consoleSession struct {
	console *pve.Console
	userID  int64
	target  string // server/vmid
	guest   string
	expires time.Time
}

// shortcut: sessioni solo in memoria, una per processo; con più repliche di OpsGate il WebSocket dovrebbe
// arrivare alla stessa replica che ha risposto al POST (oggi OpsGate è un solo processo).
var consoleSessions = struct {
	sync.Mutex
	m map[string]consoleSession
}{m: map[string]consoleSession{}}

func putConsole(cs consoleSession) (string, error) {
	b := make([]byte, 18)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	id := base64.RawURLEncoding.EncodeToString(b)
	consoleSessions.Lock()
	defer consoleSessions.Unlock()
	for k, v := range consoleSessions.m { // le sessioni mai usate non si accumulano
		if time.Now().After(v.expires) {
			delete(consoleSessions.m, k)
		}
	}
	consoleSessions.m[id] = cs
	return id, nil
}

// takeConsole restituisce la sessione una volta sola, e solo a chi l'ha chiesta.
func takeConsole(id string, userID int64) (consoleSession, bool) {
	consoleSessions.Lock()
	defer consoleSessions.Unlock()
	cs, ok := consoleSessions.m[id]
	delete(consoleSessions.m, id)
	return cs, ok && cs.userID == userID && time.Now().Before(cs.expires)
}

func (s *Server) pveConsoleOpen(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	vmid, err := strconv.Atoi(r.PathValue("vmid"))
	if err != nil || vmid < 100 || vmid > 999999999 {
		writeErr(w, 400, "invalid vmid")
		return
	}
	cfg, name, err := s.PVE.Config(r.Context(), id)
	if err != nil {
		writeErr(w, 404, "server not found")
		return
	}
	target := fmt.Sprintf("%s/%d", name, vmid)
	fail := func(code int, err error) {
		s.record(r, u, "pve.console.request", target, audit.OutcomeError, map[string]any{"error": errText(err)})
		writeErr(w, code, errText(err))
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	ov, err := cfg.Overview(ctx)
	if err != nil {
		fail(502, err)
		return
	}
	g, found := ov.Find(vmid)
	if !found {
		fail(404, fmt.Errorf("guest %d not found", vmid))
		return
	}
	k, err := cfg.OpenConsole(ctx, g)
	if err != nil {
		fail(400, err)
		return
	}
	sid, err := putConsole(consoleSession{console: k, userID: u.ID, target: target, guest: g.Name, expires: time.Now().Add(60 * time.Second)})
	if err != nil {
		fail(500, errors.New("internal error"))
		return
	}
	s.record(r, u, "pve.console.request", target, audit.OutcomeOK, map[string]any{"guest": g.Name})
	writeJSON(w, 200, map[string]string{"session": sid, "password": k.Ticket})
}

func (s *Server) pveConsole(w http.ResponseWriter, r *http.Request, u *users.User) {
	cs, ok := takeConsole(r.PathValue("session"), u.ID)
	if !ok {
		writeErr(w, 404, "console session expired: open it again")
		return
	}
	rc := http.NewResponseController(w)
	rc.SetReadDeadline(time.Time{})
	rc.SetWriteDeadline(time.Time{})
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"binary"}}) // rifiuta un'altra origine
	if err != nil {
		return
	}
	ws.SetReadLimit(1 << 20) // dal browser arrivano solo tasti e mouse

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	dctx, dcancel := context.WithTimeout(ctx, 15*time.Second)
	up, err := cs.console.Dial(dctx)
	dcancel()
	if err != nil {
		s.record(r, u, "pve.console.open", cs.target, audit.OutcomeError, map[string]any{"error": errText(err)})
		ws.Close(websocket.StatusInternalError, clip("cannot reach the console: "+errText(err), 120))
		return
	}
	s.record(r, u, "pve.console.open", cs.target, audit.OutcomeOK, map[string]any{"guest": cs.guest})
	opened := time.Now()
	defer func() {
		s.record(r.WithContext(context.WithoutCancel(r.Context())), u, "pve.console.close", cs.target, audit.OutcomeOK, map[string]any{"seconds": int(time.Since(opened).Seconds())})
	}()

	pipe := func(dst, src *websocket.Conn) { // i frame passano com'erano: VNC è binario e non ci interessa cosa contiene
		defer cancel()
		for {
			typ, b, err := src.Read(ctx)
			if err != nil || dst.Write(ctx, typ, b) != nil {
				return
			}
		}
	}
	go pipe(up, ws)
	go pipe(ws, up)
	<-ctx.Done()
	up.Close(websocket.StatusNormalClosure, "")
	ws.Close(websocket.StatusNormalClosure, "")
}
