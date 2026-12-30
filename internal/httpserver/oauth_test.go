package httpserver_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

const (
	cbURL    = "https://claude.ai/api/mcp/auth_callback"
	verifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk" // 43 caratteri, esempio di RFC 7636
)

func challengeOf(v string) string {
	sum := sha256.Sum256([]byte(v))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// noFollow: i test devono vedere i redirect, non seguirli.
var noFollow = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (e *env) form(t *testing.T, method, path string, form url.Values, cookie *http.Cookie, hdr ...string) (*http.Response, string) {
	t.Helper()
	var body io.Reader
	if method == "POST" {
		body = strings.NewReader(form.Encode())
	} else if len(form) > 0 {
		path += "?" + form.Encode()
	}
	req, _ := http.NewRequest(method, e.ts.URL+path, body)
	if method == "POST" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := noFollow.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp, string(out)
}

func authzParams(clientID string) url.Values {
	return url.Values{"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {cbURL}, "state": {"xyz"},
		"code_challenge": {challengeOf(verifier)}, "code_challenge_method": {"S256"}}
}

// extractCSRF extracts the hidden csrf token rendered in consent.html.
func extractCSRF(page string) string {
	const needle = `name="csrf" value="`
	i := strings.Index(page, needle)
	if i < 0 {
		return ""
	}
	rest := page[i+len(needle):]
	j := strings.IndexByte(rest, '"')
	if j < 0 {
		return ""
	}
	return rest[:j]
}

// authorize carica il form di consenso (per ottenere il token CSRF), invia il POST e restituisce codice e status HTTP.
func (e *env) authorize(t *testing.T, cookie *http.Cookie, clientID, level, decision string) (string, int) {
	t.Helper()
	resp, page := e.form(t, "GET", "/oauth/authorize", authzParams(clientID), cookie)
	if resp.StatusCode != 200 {
		return "", resp.StatusCode
	}
	csrf := extractCSRF(page)
	if csrf == "" {
		t.Fatalf("missing csrf token in consent page: %s", page)
	}
	f := authzParams(clientID)
	f.Set("csrf", csrf)
	f.Set("level", level)
	f.Set("decision", decision)
	resp, _ = e.form(t, "POST", "/oauth/authorize", f, cookie)
	if resp.StatusCode != 303 {
		return "", resp.StatusCode
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	if loc.Query().Get("state") != "xyz" {
		t.Fatalf("state not echoed: %s", loc)
	}
	return loc.Query().Get("code"), 303
}

func (e *env) tokenReq(t *testing.T, form url.Values) (int, map[string]any) {
	t.Helper()
	resp, body := e.form(t, "POST", "/oauth/token", form, nil)
	var out map[string]any
	json.Unmarshal([]byte(body), &out)
	return resp.StatusCode, out
}

func TestOAuthFlowForMCPClients(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)

	// Discovery e 401 che indica dove autenticarsi.
	resp, body := e.do(t, "GET", "/.well-known/oauth-authorization-server", nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"registration_endpoint"`) || !strings.Contains(string(body), `"S256"`) {
		t.Fatalf("authorization server metadata: %d %s", resp.StatusCode, body)
	}
	resp, _ = e.do(t, "POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}, nil)
	if resp.StatusCode != 401 || !strings.Contains(resp.Header.Get("WWW-Authenticate"), "/.well-known/oauth-protected-resource") {
		t.Fatalf("401 without resource_metadata: %d %q", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}

	// Registrazione: redirect non sicuri rifiutati.
	if resp, _ := e.do(t, "POST", "/oauth/register", map[string]any{"client_name": "x", "redirect_uris": []string{"http://evil.example/cb"}}, nil); resp.StatusCode != 400 {
		t.Fatalf("insecure redirect accepted: %d", resp.StatusCode)
	}
	resp, body = e.do(t, "POST", "/oauth/register", map[string]any{"client_name": "Claude <b>", "redirect_uris": []string{cbURL}, "grant_types": []string{"authorization_code"}}, nil)
	var reg struct {
		ClientID string `json:"client_id"`
	}
	json.Unmarshal(body, &reg)
	if resp.StatusCode != 201 || !strings.HasPrefix(reg.ClientID, "ogc_") {
		t.Fatalf("register: %d %s", resp.StatusCode, body)
	}

	// Senza sessione: vai al login e poi torna qui.
	resp, _ = e.form(t, "GET", "/oauth/authorize", authzParams(reg.ClientID), nil)
	if resp.StatusCode != 302 || !strings.HasPrefix(resp.Header.Get("Location"), "/login?next=%2Foauth%2Fauthorize%3F") {
		t.Fatalf("no session: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	// Con sessione: pagina di consenso, nome del client con escape HTML.
	resp, page := e.form(t, "GET", "/oauth/authorize", authzParams(reg.ClientID), admin)
	if resp.StatusCode != 200 || !strings.Contains(page, "Claude &lt;b&gt;") || !strings.Contains(page, `value="exec"`) {
		t.Fatalf("consent page: %d %s", resp.StatusCode, page)
	}
	// Redirect non registrato: errore a video, mai un redirect.
	f := authzParams(reg.ClientID)
	f.Set("redirect_uri", "https://evil.example/cb")
	if resp, _ := e.form(t, "GET", "/oauth/authorize", f, admin); resp.StatusCode != 400 || resp.Header.Get("Location") != "" {
		t.Fatalf("unregistered redirect: %d", resp.StatusCode)
	}
	// POST da un'altra origine o senza token CSRF: rifiutato (CSRF).
	f = authzParams(reg.ClientID)
	f.Set("level", "exec")
	f.Set("decision", "allow")
	if resp, _ := e.form(t, "POST", "/oauth/authorize", f, admin, "Origin", "https://evil.example"); resp.StatusCode != 403 {
		t.Fatalf("cross-origin consent: %d", resp.StatusCode)
	}
	if resp, _ := e.form(t, "POST", "/oauth/authorize", f, admin); resp.StatusCode != 403 {
		t.Fatalf("consent without csrf token accepted: %d", resp.StatusCode)
	}
	// Negato dall'utente: redirect con errore, nessun codice.
	if code, st := e.authorize(t, admin, reg.ClientID, "exec", "deny"); st != 303 || code != "" {
		t.Fatalf("deny: %d code=%q", st, code)
	}

	// Codice con verifier sbagliato: rifiutato e bruciato.
	code, _ := e.authorize(t, admin, reg.ClientID, "exec", "allow")
	tok := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {reg.ClientID}, "redirect_uri": {cbURL}, "code_verifier": {"wrong" + verifier}}
	if st, out := e.tokenReq(t, tok); st != 400 || out["error"] != "invalid_grant" {
		t.Fatalf("wrong verifier: %d %v", st, out)
	}
	tok.Set("code_verifier", verifier)
	if st, _ := e.tokenReq(t, tok); st != 400 {
		t.Fatalf("code reusable after failed attempt: %d", st)
	}

	// Scambio corretto.
	code, _ = e.authorize(t, admin, reg.ClientID, "exec", "allow")
	tok.Set("code", code)
	st, out := e.tokenReq(t, tok)
	access, _ := out["access_token"].(string)
	refresh, _ := out["refresh_token"].(string)
	if st != 200 || !strings.HasPrefix(access, "ogt_") || !strings.HasPrefix(refresh, "ogr_") || out["token_type"] != "Bearer" {
		t.Fatalf("token exchange: %d %v", st, out)
	}
	if st, _ := e.tokenReq(t, tok); st != 400 { // secondo uso dello stesso codice
		t.Fatalf("code used twice: %d", st)
	}
	if status, _ := e.rpc(t, access, "tools/list", nil); status != 200 {
		t.Fatalf("OAuth token rejected by /mcp: %d", status)
	}

	// Refresh: ruota entrambi, il vecchio refresh e il vecchio access non valgono più.
	rf := url.Values{"grant_type": {"refresh_token"}, "client_id": {reg.ClientID}, "refresh_token": {refresh}}
	st, out = e.tokenReq(t, rf)
	access2, _ := out["access_token"].(string)
	refresh2, _ := out["refresh_token"].(string)
	if st != 200 || access2 == access || refresh2 == refresh {
		t.Fatalf("refresh: %d %v", st, out)
	}
	if st, _ := e.tokenReq(t, rf); st != 400 {
		t.Fatalf("old refresh token still valid: %d", st)
	}
	if status, _ := e.rpc(t, access, "tools/list", nil); status != 401 {
		t.Fatalf("old access token still valid: %d", status)
	}

	// Scadenza.
	if _, err := e.pool.Exec(context.Background(), `UPDATE api_tokens SET expires_at = now() - interval '1 minute' WHERE client_id = $1`, reg.ClientID); err != nil {
		t.Fatal(err)
	}
	if status, _ := e.rpc(t, access2, "tools/list", nil); status != 401 {
		t.Fatalf("expired token accepted: %d", status)
	}
	// Revoca dalla pagina dei token: blocca anche il refresh.
	var id int64
	e.pool.QueryRow(context.Background(), `SELECT id FROM api_tokens WHERE client_id = $1`, reg.ClientID).Scan(&id)
	if resp, _ := e.do(t, "DELETE", "/api/tokens/"+strconv.FormatInt(id, 10), nil, admin); resp.StatusCode != 204 {
		t.Fatalf("revoke: %d", resp.StatusCode)
	}
	rf.Set("refresh_token", refresh2)
	if st, _ := e.tokenReq(t, rf); st != 400 {
		t.Fatalf("refresh works after revoke: %d", st)
	}

	// Un utente sola lettura non può concedere più di "read".
	reader := e.login(t, readerEmail, readerPass)
	resp, page = e.form(t, "GET", "/oauth/authorize", authzParams(reg.ClientID), reader)
	if resp.StatusCode != 200 || !strings.Contains(page, `value="read" checked`) ||
		strings.Contains(page, `value="exec"`) || strings.Contains(page, `value="privileged"`) {
		t.Fatal("consent must offer only read access to a read-only user")
	}
	if _, st := e.authorize(t, reader, reg.ClientID, "exec", "allow"); st != 400 {
		t.Fatalf("readonly user granted exec: %d", st)
	}
	if _, st := e.authorize(t, reader, reg.ClientID, "read", "allow"); st != 303 {
		t.Fatalf("readonly user could not grant read: %d", st)
	}

	es := e.auditEntries(t)
	if !hasAudit(es, "oauth.authorize", "ok", adminEmail) || !hasAudit(es, "oauth.authorize", "denied", adminEmail) || !hasAudit(es, "oauth.token_issued", "ok", adminEmail) {
		t.Fatalf("OAuth steps missing from audit: %+v", es)
	}
}
