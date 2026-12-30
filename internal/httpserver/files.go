package httpserver

// File manager su SFTP. Come per i comandi, UI, MCP e chat passano dallo stesso nucleo (fileDo):
// policy per classe (lettura / modifica / eliminazione), coda di approvazione e audit.
//
//	list, read           -> read  (sempre, anche per l'utente sola lettura)
//	mkdir, rename, write (file nuovo) -> write (host trusted: subito; restricted: coda)
//	delete, write con overwrite       -> root  (sempre con approvazione)
//
// Nessuna distruzione silenziosa: write crea un file nuovo (sovrascrivere è una richiesta esplicita, con approvazione,
// e avviene in modo atomico: file temporaneo + rename), rename non sostituisce un file esistente, delete può essere
// ricorsivo solo se richiesto. Il contenuto di un file in attesa di approvazione sta nel database cifrato e viene
// azzerato appena la richiesta è decisa.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/FMDigitech/opsgate/internal/approvals"
	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/inventory"
	"github.com/FMDigitech/opsgate/internal/policy"
	"github.com/FMDigitech/opsgate/internal/users"
	"github.com/pkg/sftp"
)

const (
	maxFileBytes   = 100 << 20 // upload e download; shortcut: fisso, da rendere configurabile se serve
	maxTextRead    = 256 << 10 // anteprima e lettura da strumenti MCP/chat
	maxDirEntries  = 5000
	maxPathLen     = 4096
	transferWindow = 30 * time.Minute // upload, download, scritture e cancellazioni ricorsive
	fileTimeout    = 60 * time.Second
	stagedMax      = 50 << 20 // contenuto massimo di un file in attesa di approvazione
)

type fileOp struct {
	Op   string `json:"op"` // list, read, mkdir, rename, delete, write
	Path string `json:"path"`
	To   string `json:"to,omitempty"`
	// Overwrite (solo write): sostituisce un file esistente. Recursive (solo delete): svuota e rimuove una cartella.
	Overwrite bool  `json:"overwrite,omitempty"`
	Recursive bool  `json:"recursive,omitempty"`
	Size      int64 `json:"size,omitempty"` // byte del contenuto in attesa, solo per la descrizione
}

type fileEntry struct {
	Name     string    `json:"name"`
	Path     string    `json:"path"`
	Size     int64     `json:"size"`
	IsDir    bool      `json:"is_dir"`
	IsLink   bool      `json:"is_link"`
	Mode     string    `json:"mode"`
	Modified time.Time `json:"modified"`
}

type fileOpts struct {
	via      string
	maxClass policy.Class
	approved string // != "": una persona ha già approvato (email), si salta la coda
	content  io.Reader
}

var fileClass = map[string]policy.Class{"list": policy.Read, "read": policy.Read, "mkdir": policy.Write, "rename": policy.Write, "write": policy.Write, "delete": policy.Destructive}

func classOf(o fileOp) policy.Class {
	if policy.IsSensitivePath(o.Path) || (o.To != "" && policy.IsSensitivePath(o.To)) {
		return policy.Destructive
	}
	if o.Op == "write" && o.Overwrite {
		return policy.Root
	}
	return fileClass[o.Op]
}

// cleanPath accetta solo percorsi assoluti e li normalizza (niente "..", niente NUL).
func cleanPath(p string) (string, error) {
	if p == "" || len(p) > maxPathLen || strings.ContainsRune(p, 0) || !strings.HasPrefix(p, "/") {
		return "", errors.New("path must be absolute (start with /) and at most 4096 characters")
	}
	return path.Clean(p), nil
}

func (o fileOp) validate() (fileOp, error) {
	if _, ok := fileClass[o.Op]; !ok {
		return o, fmt.Errorf("unknown file operation %q", o.Op)
	}
	var err error
	if o.Path, err = cleanPath(o.Path); err != nil {
		return o, err
	}
	if o.Op == "rename" {
		if o.To, err = cleanPath(o.To); err != nil {
			return o, err
		}
	} else if o.To != "" {
		return o, errors.New("'to' is only valid for rename")
	}
	if (o.Overwrite && o.Op != "write") || (o.Recursive && o.Op != "delete") {
		return o, errors.New("'overwrite' is only valid for write and 'recursive' only for delete")
	}
	if o.Path == "/" && fileClass[o.Op] != policy.Read {
		return o, errors.New("refusing to modify /")
	}
	return o, nil
}

func (o fileOp) describe() string {
	switch {
	case o.Op == "rename":
		return "rename " + o.Path + " → " + o.To
	case o.Op == "write" && o.Overwrite:
		return fmt.Sprintf("overwrite %s (%d bytes)", o.Path, o.Size)
	case o.Op == "write":
		return fmt.Sprintf("create %s (%d bytes)", o.Path, o.Size)
	case o.Op == "delete" && o.Recursive:
		return "delete " + o.Path + " and everything inside it"
	}
	return o.Op + " " + o.Path
}

// fileResult è la risposta di una modifica; per una richiesta in coda ha Status = statusPending.
type fileResult struct {
	Status     string `json:"status"` // ok | pending_approval
	Message    string `json:"message,omitempty"`
	ApprovalID int64  `json:"approval_id,omitempty"`
}

func (s *Server) openSFTP(ctx context.Context, r *http.Request, u *users.User, h *inventory.Host) (*sftp.Client, func(), error) {
	ssh, _, err := s.connect(ctx, r, u, h)
	if err != nil {
		return nil, nil, err
	}
	c, err := sftp.NewClient(ssh)
	if err != nil {
		ssh.Close()
		return nil, nil, fmt.Errorf("sftp is not available on this host: %w", err)
	}
	return c, func() { c.Close(); ssh.Close() }, nil
}

// fileDo applica la policy e, se consentito, esegue l'operazione. Restituisce il risultato (lista, testo o fileResult).
func (s *Server) fileDo(ctx context.Context, r *http.Request, u *users.User, h *inventory.Host, op fileOp, opt fileOpts) (out any, err error) {
	if op, err = op.validate(); err != nil {
		return nil, err
	}
	class := classOf(op)
	detail := map[string]any{"op": op.Op, "path": op.Path, "class": class.String(), "via": opt.via}
	if op.To != "" {
		detail["to"] = op.To
	}
	if op.Overwrite {
		detail["overwrite"] = true
	}
	if op.Recursive {
		detail["recursive"] = true
	}
	if opt.approved != "" {
		detail["approved_by"] = opt.approved
	}
	denied := func(msg string) (any, error) {
		detail["error"] = msg
		s.record(r, u, "file."+op.Op, h.Name, audit.OutcomeDenied, detail)
		return nil, errors.New(msg)
	}

	if h.CredentialID == 0 {
		return denied("assign an SSH credential to this host before connecting")
	}
	if opt.approved == "" {
		decision := policy.Decide(h.Profile, class)
		switch {
		case class > opt.maxClass:
			return denied("this access level does not allow " + class.String() + " operations; use a token with a higher level")
		case decision == policy.NeedsApproval && !isAdminManualUI(u, opt.via):
			payload := ""
			if op.Op == "write" { // il contenuto aspetta, cifrato, insieme alla richiesta
				buf, err := io.ReadAll(io.LimitReader(opt.content, stagedMax+1))
				if err != nil {
					return nil, err
				}
				if len(buf) > stagedMax {
					return denied(fmt.Sprintf("files waiting for approval are limited to %d MiB", stagedMax>>20))
				}
				if payload, err = s.Box.Seal(buf); err != nil {
					s.Log.Error("seal staged file", "error", err)
					return nil, errors.New("could not store the file for approval")
				}
				op.Size = int64(len(buf))
			}
			raw, _ := json.Marshal(op)
			id, err := s.Approvals.CreateOp(ctx, u.ID, opt.via, h.ID, op.describe(), class.String(), int(fileTimeout/time.Second), raw, payload)
			if err != nil {
				s.Log.Error("approval create", "error", err)
				return nil, errors.New("could not queue the approval request")
			}
			detail["approval_id"] = id
			s.record(r, u, "approval.request", h.Name, audit.OutcomePending, detail)
			s.notifyApprovalPending(id, u.Email, opt.via, h.Name, op.describe())
			return fileResult{Status: statusPending, ApprovalID: id,
				Message: "approval required (" + op.describe() + " on a " + h.Profile + " host): a person must approve request " + fmt.Sprint(id) + " in OpsGate. Do not retry; check it with get_job"}, nil
		}
	}

	timeout := fileTimeout
	if op.Op == "write" || op.Recursive {
		timeout = transferWindow
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c, closeAll, err := s.openSFTP(cctx, r, u, h)
	if err != nil {
		detail["error"] = errText(err)
		s.record(r, u, "file."+op.Op, h.Name, audit.OutcomeError, detail)
		return nil, errors.New(errText(err))
	}
	defer closeAll()

	out, err = runSFTP(c, op, opt.content, detail)
	outcome := audit.OutcomeOK
	if err != nil {
		outcome, detail["error"] = audit.OutcomeError, err.Error()
	}
	s.record(r, u, "file."+op.Op, h.Name, outcome, detail)
	return out, err
}

func runSFTP(c *sftp.Client, op fileOp, content io.Reader, detail map[string]any) (any, error) {
	switch op.Op {
	case "list":
		infos, err := c.ReadDir(op.Path)
		if err != nil {
			return nil, err
		}
		out := make([]fileEntry, 0, len(infos))
		for _, fi := range infos {
			out = append(out, fileEntry{fi.Name(), path.Join(op.Path, fi.Name()), fi.Size(), fi.IsDir(), fi.Mode()&os.ModeSymlink != 0, fi.Mode().String(), fi.ModTime()})
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].IsDir != out[j].IsDir {
				return out[i].IsDir
			}
			return out[i].Name < out[j].Name
		})
		if len(out) > maxDirEntries {
			out = out[:maxDirEntries]
		}
		detail["entries"] = len(out)
		return out, nil

	case "read":
		f, err := c.Open(op.Path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil {
			return nil, err
		}
		if fi.IsDir() {
			return nil, errors.New("is a directory")
		}
		buf, err := io.ReadAll(io.LimitReader(f, maxTextRead))
		if err != nil {
			return nil, err
		}
		if bytes.IndexByte(buf, 0) >= 0 {
			return nil, errors.New("binary file: download it from the UI instead")
		}
		detail["bytes"] = len(buf)
		return map[string]any{"path": op.Path, "size": fi.Size(), "truncated": fi.Size() > int64(len(buf)), "content": string(buf)}, nil

	case "mkdir":
		if err := c.Mkdir(op.Path); err != nil {
			return nil, err
		}
	case "rename":
		if _, err := c.Lstat(op.To); err == nil {
			return nil, errors.New("destination already exists")
		}
		if err := c.Rename(op.Path, op.To); err != nil {
			return nil, err
		}
	case "delete":
		fi, err := c.Lstat(op.Path)
		if err != nil {
			return nil, err
		}
		switch {
		case fi.IsDir() && op.Recursive:
			n, err := removeAll(c, op.Path)
			detail["removed"] = n
			if err != nil {
				return nil, fmt.Errorf("removed %d items before failing: %w", n, err)
			}
		case fi.IsDir():
			err = c.RemoveDirectory(op.Path)
		default:
			err = c.Remove(op.Path)
		}
		if err != nil {
			return nil, err
		}
	case "write":
		if op.Overwrite {
			return overwrite(c, op.Path, content, detail)
		}
		return writeNew(c, op.Path, content, detail)
	}
	return fileResult{Status: "ok", Message: op.describe()}, nil
}

var errExists = errors.New("file already exists: upload it again with overwrite")

// copyTo crea il file p (che non deve esistere) e se la copia fallisce lo rimuove.
// Se mode != 0 imposta i permessi PRIMA di scrivere il contenuto, così file ristretti (es. 0600) non restano mai leggibili da altri.
func copyTo(c *sftp.Client, p string, content io.Reader, mode os.FileMode) (int64, error) {
	f, err := c.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return 0, err
	}
	if mode != 0 {
		if err := f.Chmod(mode); err != nil {
			f.Close()
			c.Remove(p)
			return 0, fmt.Errorf("could not preserve file permissions: %w", err)
		}
	}
	n, err := io.Copy(f, content)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		c.Remove(p)
	}
	return n, err
}

func writeNew(c *sftp.Client, p string, content io.Reader, detail map[string]any) (any, error) {
	if _, err := c.Lstat(p); err == nil {
		return nil, errExists
	}
	n, err := copyTo(c, p, content, 0)
	if err != nil {
		return nil, err
	}
	detail["bytes"] = n
	return fileResult{Status: "ok", Message: fmt.Sprintf("wrote %d bytes to %s", n, p)}, nil
}

// overwrite sostituisce il file in modo atomico: scrive un file temporaneo accanto e lo rinomina sopra l'originale,
// mantenendo i permessi. Se il file non esiste lo crea.
func overwrite(c *sftp.Client, p string, content io.Reader, detail map[string]any) (any, error) {
	fi, err := c.Stat(p)
	if err != nil {
		return writeNew(c, p, content, detail)
	}
	if fi.IsDir() {
		return nil, errors.New("is a directory")
	}
	tmp := p + ".opsgate-" + randomID()
	n, err := copyTo(c, tmp, content, fi.Mode().Perm())
	if err != nil {
		return nil, err
	}
	if err := c.PosixRename(tmp, p); err != nil {
		// server senza posix-rename: rimuove e rinomina (breve finestra senza file)
		if rerr := c.Remove(p); rerr != nil {
			c.Remove(tmp)
			return nil, rerr
		}
		if rerr := c.Rename(tmp, p); rerr != nil {
			return nil, fmt.Errorf("could not move the new content into place (it is saved as %s): %w", tmp, rerr)
		}
	}
	detail["bytes"] = n
	return fileResult{Status: "ok", Message: fmt.Sprintf("overwrote %s with %d bytes", p, n)}, nil
}

// removeAll cancella una cartella e tutto il suo contenuto (non segue i link simbolici). Restituisce quanti elementi ha rimosso.
func removeAll(c *sftp.Client, root string) (int, error) {
	var paths []string
	w := c.Walk(root)
	for w.Step() {
		if err := w.Err(); err != nil {
			return 0, err
		}
		paths = append(paths, w.Path())
	}
	removed := 0
	for i := len(paths) - 1; i >= 0; i-- { // dal più profondo
		fi, err := c.Lstat(paths[i])
		if err == nil && fi.IsDir() {
			err = c.RemoveDirectory(paths[i])
		} else if err == nil {
			err = c.Remove(paths[i])
		}
		if err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}

// --- UI -------------------------------------------------------------------------------------------------

func (s *Server) fileHost(w http.ResponseWriter, r *http.Request, u *users.User) (*inventory.Host, bool) {
	id, ok := pathID(w, r)
	if !ok {
		return nil, false
	}
	h, err := s.hostFor(r.Context(), u, id)
	if err != nil {
		s.inventoryErr(w, "host get", err)
		return nil, false
	}
	return h, true
}

func uiClass(u *users.User) policy.Class {
	switch u.Role {
	case users.RoleAdmin:
		return policy.Destructive
	case users.RoleOperator: // what the "exec" level does: changes, but nothing that needs sudo or privileges
		return policy.Write
	}
	return policy.Read
}

// fileJSON gestisce le operazioni che si chiamano con una query o un piccolo corpo JSON e rispondono in JSON.
func (s *Server) fileJSON(op string) func(http.ResponseWriter, *http.Request, *users.User) {
	return func(w http.ResponseWriter, r *http.Request, u *users.User) {
		h, ok := s.fileHost(w, r, u)
		if !ok {
			return
		}
		o := fileOp{Op: op}
		if r.Method == http.MethodGet {
			o.Path = r.URL.Query().Get("path")
		} else {
			var req struct {
				Path, To  string
				Recursive bool
			}
			if !decode(w, r, &req) {
				return
			}
			o.Path, o.To, o.Recursive = req.Path, req.To, req.Recursive
		}
		out, err := s.fileDo(r.Context(), r, u, h, o, fileOpts{via: "ui", maxClass: uiClass(u)})
		if err != nil {
			writeErr(w, fileStatus(err), err.Error())
			return
		}
		if fr, ok := out.(fileResult); ok && fr.Status == statusPending {
			writeJSON(w, 202, fr)
			return
		}
		writeJSON(w, 200, out)
	}
}

func fileStatus(err error) int {
	switch {
	case errors.Is(err, errExists):
		return 409
	case errors.Is(err, os.ErrNotExist):
		return 404
	case errors.Is(err, os.ErrPermission):
		return 403
	}
	return 400
}

func (s *Server) download(w http.ResponseWriter, r *http.Request, u *users.User) {
	h, ok := s.fileHost(w, r, u)
	if !ok {
		return
	}
	op, err := fileOp{Op: "read", Path: r.URL.Query().Get("path")}.validate()
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	detail := map[string]any{"op": "download", "path": op.Path, "class": "read", "via": "ui"}
	fail := func(status int, msg string) {
		detail["error"] = msg
		s.record(r, u, "file.download", h.Name, audit.OutcomeError, detail)
		writeErr(w, status, msg)
	}
	ctx, cancel := context.WithTimeout(r.Context(), transferWindow)
	defer cancel()
	c, closeAll, err := s.openSFTP(ctx, r, u, h)
	if err != nil {
		fail(502, errText(err))
		return
	}
	defer closeAll()
	f, err := c.Open(op.Path)
	if err != nil {
		fail(fileStatus(err), err.Error())
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	switch {
	case err != nil:
		fail(502, err.Error())
		return
	case fi.IsDir():
		fail(400, "is a directory")
		return
	case fi.Size() > maxFileBytes:
		fail(413, fmt.Sprintf("file is larger than the %d MiB download limit", maxFileBytes>>20))
		return
	}
	http.NewResponseController(w).SetWriteDeadline(time.Now().Add(transferWindow))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", path.Base(op.Path)))
	w.Header().Set("Content-Length", fmt.Sprint(fi.Size()))
	n, err := io.Copy(w, f)
	detail["bytes"] = n
	outcome := audit.OutcomeOK
	if err != nil {
		outcome, detail["error"] = audit.OutcomeError, err.Error()
	}
	s.record(r, u, "file.download", h.Name, outcome, detail)
}

func (s *Server) upload(w http.ResponseWriter, r *http.Request, u *users.User) {
	h, ok := s.fileHost(w, r, u)
	if !ok {
		return
	}
	rc := http.NewResponseController(w)
	rc.SetReadDeadline(time.Now().Add(transferWindow))
	rc.SetWriteDeadline(time.Now().Add(transferWindow))
	tooBig := fmt.Sprintf("file is larger than the %d MiB upload limit", maxFileBytes>>20)
	if r.ContentLength > maxFileBytes {
		writeErr(w, 413, tooBig)
		return
	}
	out, err := s.fileDo(r.Context(), r, u, h, fileOp{Op: "write", Path: r.URL.Query().Get("path"), Overwrite: r.URL.Query().Get("overwrite") == "1"},
		fileOpts{via: "ui", maxClass: uiClass(u), content: r.Body})
	var big *http.MaxBytesError
	switch {
	case errors.As(err, &big):
		writeErr(w, 413, tooBig)
	case err != nil:
		writeErr(w, fileStatus(err), err.Error())
	default:
		if fr, ok := out.(fileResult); ok && fr.Status == statusPending {
			writeJSON(w, 202, fr)
			return
		}
		writeJSON(w, 201, out)
	}
}

// limitBody: 64 KiB ovunque, tranne il caricamento di file.
func limitBody(next http.Handler) http.Handler {
	small := http.MaxBytesHandler(next, maxBody)
	big := http.MaxBytesHandler(next, maxFileBytes)
	report := http.MaxBytesHandler(next, maxAgentReport)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/files/upload") {
			big.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/api/agent/report" {
			report.ServeHTTP(w, r)
			return
		}
		small.ServeHTTP(w, r)
	})
}

// approvedFileOp esegue una modifica di file già approvata da una persona (chiamata da approve).
func (s *Server) approvedFileOp(ctx context.Context, r *http.Request, requester *users.User, a *approvals.Approval, approver string, content []byte) execResult {
	res := execResult{HostID: a.HostID, HostName: a.HostName}
	started := time.Now()
	h, err := s.hostFor(ctx, requester, a.HostID)
	if err == nil {
		var op fileOp
		if err = json.Unmarshal(a.Op, &op); err == nil {
			var out any
			if out, err = s.fileDo(ctx, r, requester, h, op, fileOpts{via: a.Via, maxClass: uiClass(requester), approved: approver, content: bytes.NewReader(content)}); err == nil {
				res.Status, res.Stdout = "ok", out.(fileResult).Message
			}
		}
	}
	if err != nil {
		res.Status, res.Error = "error", err.Error()
	}
	res.DurationMS = int(time.Since(started).Milliseconds())
	return res
}
