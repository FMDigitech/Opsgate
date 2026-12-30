package httpserver

// OAuth 2.1 per i client MCP (Claude.ai, ChatGPT): metadati di discovery, registrazione dinamica (RFC 7591),
// autorizzazione con consenso dell'utente loggato + PKCE S256, scambio e rotazione del token.
// Solo client pubblici (nessun client secret). Il livello del token lo sceglie l'utente nella schermata di consenso.
// shortcut: niente CORS su /oauth/* (i client MCP chiamano dal server, non dal browser); da aggiungere per client in-browser.

import (
	_ "embed"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/tokens"
	"github.com/FMDigitech/opsgate/internal/users"
)

// baseURL è l'indirizzo pubblico con cui il client ci ha raggiunti (dietro proxy serve OPSGATE_TRUST_PROXY=true).
func (s *Server) baseURL(r *http.Request) string {
	scheme := "http"
	if s.isHTTPS(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// resourceMetadataURL è quello che /mcp indica nel 401 perché il client sappia dove autenticarsi.
func (s *Server) resourceMetadataURL(r *http.Request) string {
	return s.baseURL(r) + "/.well-known/oauth-protected-resource"
}

func (s *Server) oauthResourceMeta(w http.ResponseWriter, r *http.Request) {
	b := s.baseURL(r)
	writeJSON(w, 200, map[string]any{"resource": b + "/mcp", "authorization_servers": []string{b}, "bearer_methods_supported": []string{"header"}})
}

func (s *Server) oauthServerMeta(w http.ResponseWriter, r *http.Request) {
	b := s.baseURL(r)
	writeJSON(w, 200, map[string]any{
		"issuer":                                b,
		"authorization_endpoint":                b + "/oauth/authorize",
		"token_endpoint":                        b + "/oauth/token",
		"registration_endpoint":                 b + "/oauth/register",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none"},
	})
}

func oauthErr(w http.ResponseWriter, status int, code, desc string) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, map[string]string{"error": code, "error_description": desc})
}

func (s *Server) oauthRegister(w http.ResponseWriter, r *http.Request) {
	if !s.oauthLimit.Allow(s.clientIP(r)) {
		oauthErr(w, 429, "invalid_request", "too many requests, retry in a minute")
		return
	}
	var req struct {
		ClientName   string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
	}
	// Niente DisallowUnknownFields: RFC 7591 prevede molti campi che ignoriamo.
	if json.NewDecoder(r.Body).Decode(&req) != nil {
		oauthErr(w, 400, "invalid_client_metadata", "invalid JSON")
		return
	}
	c, err := s.Tokens.RegisterClient(r.Context(), req.ClientName, req.RedirectURIs)
	switch {
	case errors.Is(err, tokens.ErrInvalid):
		oauthErr(w, 400, "invalid_redirect_uri", "redirect_uris: 1-5 https URLs (or http on localhost)")
	case err != nil:
		s.Log.Error("oauth register", "error", err)
		oauthErr(w, 500, "server_error", "internal error")
	default:
		// Non nell'audit: la registrazione è anonima e aperta, un attacco lo riempirebbe. Conta la decisione dell'utente (oauth.authorize).
		s.Log.Info("oauth client registered", "name", c.Name, "ip", s.clientIP(r))
		writeJSON(w, 201, map[string]any{
			"client_id": c.ID, "client_name": c.Name, "redirect_uris": c.RedirectURIs,
			"grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"},
			"token_endpoint_auth_method": "none",
		})
	}
}

//go:embed consent.html
var consentHTML string

var consentPage = template.Must(template.New("consent").Parse(consentHTML))

func (s *Server) consent(w http.ResponseWriter, status int, data map[string]any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := consentPage.Execute(w, data); err != nil {
		s.Log.Error("consent page", "error", err)
	}
}

func redirectTo(w http.ResponseWriter, r *http.Request, base string, params map[string]string) {
	u, _ := url.Parse(base) // già validato alla registrazione
	q := u.Query()
	for k, v := range params {
		if v != "" {
			q.Set(k, v)
		}
	}
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusSeeOther)
}

// oauthAuthorize: GET mostra il consenso (dopo il login), POST registra la decisione.
func (s *Server) oauthAuthorize(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.consent(w, 400, map[string]any{"Error": "Malformed request."})
		return
	}
	q := r.Form
	if r.Method == http.MethodPost {
		q = r.PostForm
	}
	client, err := s.Tokens.Client(r.Context(), q.Get("client_id"))
	redirect := q.Get("redirect_uri")
	// Client o redirect sconosciuti: mai redirigere, si mostra l'errore qui.
	if err != nil || !slices.Contains(client.RedirectURIs, redirect) {
		s.consent(w, 400, map[string]any{"Error": "Unknown client or redirect URI."})
		return
	}
	state, challenge := q.Get("state"), q.Get("code_challenge")
	fail := func(code string) { redirectTo(w, r, redirect, map[string]string{"error": code, "state": state}) }
	if q.Get("response_type") != "code" {
		fail("unsupported_response_type")
		return
	}
	if q.Get("code_challenge_method") != "S256" || len(challenge) < 43 || len(challenge) > 128 {
		fail("invalid_request")
		return
	}

	var u *users.User
	if c, err := r.Cookie(cookieName); err == nil {
		u, _ = s.Auth.UserFromToken(r.Context(), c.Value)
	}
	if u == nil {
		if r.Method == http.MethodPost {
			writeErr(w, 401, "unauthorized")
			return
		}
		http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
		return
	}
	if u.MustChangePassword {
		writeErr(w, 403, "change your password first")
		return
	}
	host := ""
	if pu, err := url.Parse(redirect); err == nil {
		host = pu.Host
	}

	csrfScope := "oauth:" + client.ID + ":" + redirect + ":" + challenge
	if r.Method == http.MethodGet {
		s.consent(w, 200, map[string]any{
			"Client": client.Name, "Email": u.Email, "Host": host, "Admin": u.Role == users.RoleAdmin,
			"Hidden": map[string]string{
				"client_id": client.ID, "redirect_uri": redirect, "state": state, "response_type": "code",
				"code_challenge": challenge, "code_challenge_method": "S256",
				"csrf": s.Auth.CSRFToken(u.ID, u.TokenVersion, csrfScope),
			},
		})
		return
	}
	if !s.Auth.ValidCSRF(u.ID, u.TokenVersion, csrfScope, q.Get("csrf")) {
		s.consent(w, 403, map[string]any{"Error": "Invalid or expired authorization form. Go back and try again."})
		return
	}

	level := q.Get("level")
	if q.Get("decision") != "allow" {
		s.record(r, u, "oauth.authorize", client.Name, audit.OutcomeDenied, map[string]any{"redirect_host": host})
		fail("access_denied")
		return
	}
	// Un utente sola lettura non può dare più di "read", come per i token manuali.
	if !tokens.ValidLevel(level) || (u.Role != users.RoleAdmin && level != tokens.LevelRead) {
		s.consent(w, 400, map[string]any{"Error": "Invalid access level."})
		return
	}
	// Prima l'audit, poi il codice: senza traccia nessun accesso viene concesso.
	if s.record(r, u, "oauth.authorize", client.Name, audit.OutcomeOK, map[string]any{"level": level, "redirect_host": host}) != nil {
		writeErr(w, 500, "internal error")
		return
	}
	code, err := s.Tokens.NewCode(r.Context(), client.ID, u.ID, level, redirect, challenge)
	if err != nil {
		s.Log.Error("oauth code", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	redirectTo(w, r, redirect, map[string]string{"code": code, "state": state})
}

func (s *Server) oauthToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.oauthLimit.Allow(s.clientIP(r)) {
		oauthErr(w, 429, "invalid_request", "too many requests, retry in a minute")
		return
	}
	if err := r.ParseForm(); err != nil {
		oauthErr(w, 400, "invalid_request", "malformed form body")
		return
	}
	f := r.PostForm
	var access, refresh string
	var err error
	switch f.Get("grant_type") {
	case "authorization_code":
		var t *tokens.Token
		access, refresh, t, err = s.Tokens.Exchange(r.Context(), f.Get("code"), f.Get("client_id"), f.Get("redirect_uri"), f.Get("code_verifier"))
		if err == nil {
			if u, e := s.Users.GetByID(r.Context(), t.UserID); e == nil {
				s.record(r, u, "oauth.token_issued", t.Name, audit.OutcomeOK, map[string]any{"level": t.Level}) // il refresh non si audita: avviene ogni ora
			}
		}
	case "refresh_token":
		access, refresh, err = s.Tokens.Refresh(r.Context(), f.Get("client_id"), f.Get("refresh_token"))
	default:
		oauthErr(w, 400, "unsupported_grant_type", "use authorization_code or refresh_token")
		return
	}
	switch {
	case errors.Is(err, tokens.ErrGrant):
		oauthErr(w, 400, "invalid_grant", "code or refresh token is invalid, expired or already used")
	case err != nil:
		s.Log.Error("oauth token", "error", err)
		oauthErr(w, 500, "server_error", "internal error")
	default:
		writeJSON(w, 200, map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": int(tokens.AccessTTL / time.Second), "refresh_token": refresh})
	}
}
