package server_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"ducktainer/internal/config"
)

func startScopedDocker(t *testing.T) (string, *[]string) {
	t.Helper()
	var calls []string
	mux := http.NewServeMux()
	js := func(w http.ResponseWriter, body string) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(body))
	}
	mux.HandleFunc("/containers/json", func(w http.ResponseWriter, r *http.Request) {
		js(w, `[{"Id":"c1","Names":["/db"],"Labels":{}},{"Id":"c2","Names":["/web-1"],"Labels":{"team":"a"}},{"Id":"c3","Names":["/cache"],"Labels":{"team":"a"}}]`)
	})
	for id, name := range map[string]string{"c1": "/db", "c2": "/web-1", "c3": "/cache"} {
		lbl := `{"team":"a"}`
		if id == "c1" {
			lbl = `{}`
		}
		mux.HandleFunc("/containers/"+id+"/json", func(w http.ResponseWriter, r *http.Request) {
			js(w, `{"Id":"`+id+`","Name":"`+name+`","Config":{"Labels":`+lbl+`}}`)
		})
		mux.HandleFunc("/containers/"+id+"/restart", func(w http.ResponseWriter, r *http.Request) {
			calls = append(calls, "restart "+id)
			w.WriteHeader(http.StatusNoContent)
		})
	}
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts.URL, &calls
}

func TestScopedTokens(t *testing.T) {
	srv, cfg, cleanup := newTestServer(t)
	defer cleanup()
	dockerURL, calls := startScopedDocker(t)
	_ = cfg.Update(func(c *config.Config) error {
		c.Endpoints = []config.Endpoint{{Name: "local", URL: dockerURL}, {Name: "other", URL: dockerURL}}
		return nil
	})
	h := srv.Handler()
	admin := "test-admin-token"

	create := func(body string) string {
		rec := doReq(h, "POST", "/api/settings/tokens", admin, []byte(body))
		if rec.Code != 200 {
			t.Fatalf("create %s: %d %s", body, rec.Code, rec.Body)
		}
		var out struct{ Token string }
		json.Unmarshal(rec.Body.Bytes(), &out)
		return out.Token
	}
	code := func(method, path, tok string) int { return doReq(h, method, path, tok, nil).Code }

	// default scope is read only
	ro := create(`{"name":"ro"}`)
	if code("GET", "/api/e/local/containers", ro) != 200 {
		t.Fatal("read should work")
	}
	if code("POST", "/api/e/local/containers/c1/action/restart", ro) != 403 {
		t.Fatal("restart needs containers:lifecycle")
	}

	// restart-only token, limited to one endpoint and to label team=a
	rs := create(`{"name":"restarter","scopes":["containers:read","containers:lifecycle"],"endpoints":["local"],"containers":["label:team=a"]}`)
	if c := code("POST", "/api/e/local/containers/c2/action/restart", rs); c != 204 && c != 200 {
		t.Fatalf("restart web-1: %d", c)
	}
	if len(*calls) != 1 || (*calls)[0] != "restart c2" {
		t.Fatalf("calls: %v", *calls)
	}
	if code("POST", "/api/e/local/containers/c1/action/restart", rs) != 403 {
		t.Fatal("db has no label, must be refused")
	}
	if code("POST", "/api/e/other/containers/c2/action/restart", rs) != 403 {
		t.Fatal("other endpoint must be refused")
	}
	if code("GET", "/api/e/local/containers/c2/exec", rs) != 403 || code("DELETE", "/api/e/local/containers/c2", rs) != 403 {
		t.Fatal("exec/delete must be refused")
	}
	if code("GET", "/api/settings", rs) != 403 || code("POST", "/api/settings/tokens", rs) != 403 {
		t.Fatal("settings must be refused")
	}
	rec := doReq(h, "GET", "/api/e/local/containers", rs, nil)
	if n := strings.Count(rec.Body.String(), `"Id"`); rec.Code != 200 || n != 2 || strings.Contains(rec.Body.String(), `"c1"`) {
		t.Fatalf("list must be filtered: %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(doReq(h, "GET", "/api/endpoints", rs, nil).Body.String(), `"local"`) ||
		strings.Contains(doReq(h, "GET", "/api/endpoints", rs, nil).Body.String(), `"other"`) {
		t.Fatal("endpoint list must be filtered")
	}

	// stored hashed; uses are audited with the token name
	raw, _ := os.ReadFile(cfg.Path())
	if strings.Contains(string(raw), rs) {
		t.Fatal("token stored in clear")
	}
	time.Sleep(50 * time.Millisecond)
	audit, _ := os.ReadFile(strings.TrimSuffix(cfg.Path(), "config.json") + "audit.log")
	if !strings.Contains(string(audit), "token:restarter") || !strings.Contains(string(audit), `"method":"GET"`) {
		t.Fatalf("audit lacks token uses: %s", audit)
	}

	// rotate invalidates the old value; revoke removes it; expiry
	rec = doReq(h, "POST", "/api/settings/tokens/restarter/rotate", admin, nil)
	var nt struct{ Token string }
	json.Unmarshal(rec.Body.Bytes(), &nt)
	if code("GET", "/api/e/local/containers", rs) != 401 || code("GET", "/api/e/local/containers", nt.Token) != 200 {
		t.Fatal("rotate")
	}
	if code("DELETE", "/api/settings/tokens/restarter", admin) != 200 || code("GET", "/api/e/local/containers", nt.Token) != 401 {
		t.Fatal("revoke")
	}
	_ = cfg.Update(func(c *config.Config) error { c.APITokens[0].Expires = time.Now().Add(-time.Minute).Unix(); return nil })
	if code("GET", "/api/e/local/containers", ro) != 401 {
		t.Fatal("expired token must not work")
	}
	if code("POST", "/api/settings/tokens", admin) == 200 {
		t.Fatal("empty name must fail")
	}
	if code("POST", "/api/login", "") == 200 {
		t.Fatal("login")
	}
}
