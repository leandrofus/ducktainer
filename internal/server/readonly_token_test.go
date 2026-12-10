package server_test

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ducktainer/internal/config"
)

func startFakeDocker(t *testing.T) (string, func()) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "docker.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[{"Id":"c1","Names":["/db"],"Image":"postgres:16","Command":"postgres","State":"running","Status":"Up 2 hours (healthy)"}]`))
	})
	mux.HandleFunc("/containers/c1/json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{
			"Id": "c1",
			"Name": "/db",
			"State": {"Running": true, "Status": "running", "Health": {"Status": "healthy"}},
			"HostConfig": {"RestartPolicy": {"Name": "unless-stopped", "MaximumRetryCount": 0}},
			"Config": {
				"Image": "postgres:16",
				"Cmd": ["postgres", "-c", "max_connections=100"],
				"Tty": true,
				"Env": ["PATH=/usr/local/bin:/usr/bin", "POSTGRES_PASSWORD=super=secret", "EMPTY=", "BARE_VAR"]
			}
		}`))
	})
	mux.HandleFunc("/containers/c-null-env/json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"Id":"c-null-env","Name":"/empty","State":{"Running":false},"Config":{"Image":"scratch","Env":null}}`))
	})
	mux.HandleFunc("/containers/c1/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"read":"2026-01-01T00:00:00Z","cpu_stats":{"cpu_usage":{"total_usage":200},"system_cpu_usage":1000,"online_cpus":2},"precpu_stats":{"cpu_usage":{"total_usage":100},"system_cpu_usage":500},"memory_stats":{"usage":1024,"limit":4096}}`))
	})
	mux.HandleFunc("/containers/c1/logs", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Write([]byte("2026-01-01T00:00:00Z ready to accept connections\n"))
	})
	mux.HandleFunc("/containers/c1/top", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"Titles":["UID","PID","CMD"],"Processes":[["postgres","1","postgres"]]}`))
	})
	mux.HandleFunc("/services", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[{"ID":"s1","Spec":{"Name":"web","TaskTemplate":{"ContainerSpec":{"Image":"nginx","Env":["API_KEY=secret123","PORT=8080"]}}}}]`))
	})
	mux.HandleFunc("/services/s1", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"ID":"s1","Spec":{"Name":"web","TaskTemplate":{"ContainerSpec":{"Image":"nginx","Env":["API_KEY=secret123","PORT=8080"]}}},"PreviousSpec":{"TaskTemplate":{"ContainerSpec":{"Env":["OLD_SECRET=abc"]}}}}`))
	})
	mux.HandleFunc("/tasks", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[]`))
	})
	mux.HandleFunc("/nodes", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[]`))
	})
	mux.HandleFunc("/info", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"ServerVersion":"27.0.0","OperatingSystem":"Linux","Containers":1,"ContainersRunning":1}`))
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	return "unix://" + sock, func() { srv.Close(); ln.Close() }
}

func doReq(h http.Handler, method, path, token string, body []byte) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Host = "ducktainer.local:9900"
	req.RemoteAddr = "127.0.0.1:12345"
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	h.ServeHTTP(rec, req)
	return rec
}

func TestReadOnlyTokenAndInspectEnvRedaction(t *testing.T) {
	srv, cfg, cleanup := newTestServer(t)
	defer cleanup()

	dockerURL, stopDocker := startFakeDocker(t)
	defer stopDocker()

	if err := cfg.Update(func(c *config.Config) error {
		c.Endpoints = []config.Endpoint{{Name: "local", URL: dockerURL}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	h := srv.Handler()
	adminTok := "test-admin-token"

	// 1. Initially no read-only token is configured.
	rec := doReq(h, "GET", "/api/settings/access", adminTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("access info: got %d (%s)", rec.Code, rec.Body.String())
	}
	var acc struct {
		ReadOnlyToken bool `json:"readonly_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &acc); err != nil {
		t.Fatal(err)
	}
	if acc.ReadOnlyToken {
		t.Fatal("expected readonly_token=false initially")
	}

	// 2. Admin generates a read-only token.
	rec = doReq(h, "POST", "/api/settings/readonly-token", adminTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("create readonly token: got %d (%s)", rec.Code, rec.Body.String())
	}
	var tokResp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &tokResp); err != nil || tokResp.Token == "" {
		t.Fatalf("invalid token response: %s", rec.Body.String())
	}
	roTok := tokResp.Token

	// Token is stored hashed, never in plaintext.
	rawCfg, err := os.ReadFile(cfg.Path())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawCfg), roTok) {
		t.Fatal("read-only token must not be stored in plaintext")
	}

	// Access info now reports readonly_token=true.
	rec = doReq(h, "GET", "/api/settings/access", adminTok, nil)
	json.Unmarshal(rec.Body.Bytes(), &acc)
	if !acc.ReadOnlyToken {
		t.Fatal("expected readonly_token=true after creation")
	}

	// 3. /api/me reports viewer role for the read-only token.
	rec = doReq(h, "GET", "/api/me", roTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/me with ro token: got %d (%s)", rec.Code, rec.Body.String())
	}
	var me struct {
		User   string `json:"user"`
		Role   string `json:"role"`
		Method string `json:"method"`
	}
	json.Unmarshal(rec.Body.Bytes(), &me)
	if me.Role != "viewer" || me.Method != "readonly-token" {
		t.Fatalf("unexpected /api/me: %+v", me)
	}

	// 4. Read-only token can read containers, inspect, stats, logs, top, endpoints.
	for _, path := range []string{
		"/api/endpoints",
		"/api/e/local/containers",
		"/api/e/local/containers/c1",
		"/api/e/local/containers/c1/spec",
		"/api/e/local/containers/c1/stats?stream=0",
		"/api/e/local/containers/c1/logs?tail=10&follow=0",
		"/api/e/local/containers/c1/top",
	} {
		rec = doReq(h, "GET", path, roTok, nil)
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s with ro token: got %d (%s), want 200", path, rec.Code, rec.Body.String())
		}
	}

	// 5. Read-only token is denied all actions, shells, files, settings and token management.
	denied := []struct{ method, path string }{
		{"POST", "/api/e/local/containers/c1/action/restart"},
		{"POST", "/api/e/local/containers/c1/action/stop"},
		{"DELETE", "/api/e/local/containers/c1"},
		{"POST", "/api/e/local/containers/c1/recreate"},
		{"POST", "/api/e/local/containers"},
		{"GET", "/api/e/local/containers/c1/exec"},
		{"GET", "/api/e/local/containers/c1/files"},
		{"GET", "/api/e/local/containers/c1/download"},
		{"GET", "/api/e/local/swarm/tokens"},
		{"GET", "/api/settings"},
		{"GET", "/api/settings/access"},
		{"POST", "/api/settings/rotate-token"},
		{"POST", "/api/settings/readonly-token"},
		{"DELETE", "/api/settings/readonly-token"},
		{"GET", "/api/registries"},
		{"GET", "/api/audit"},
	}
	for _, tc := range denied {
		rec = doReq(h, tc.method, tc.path, roTok, nil)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s with ro token: got %d (%s), want 403", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// Read-only token is not an agent credential.
	if rec = doReq(h, "GET", "/api/agent/binary", roTok, nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("agent binary with ro token: got %d, want 401", rec.Code)
	}

	// 6. Inspect env redaction: read-only token always gets variable names only.
	wantNames := []string{"PATH", "POSTGRES_PASSWORD", "EMPTY", "BARE_VAR"}
	wantFull := []string{"PATH=/usr/local/bin:/usr/bin", "POSTGRES_PASSWORD=super=secret", "EMPTY=", "BARE_VAR"}

	for _, path := range []string{"/api/e/local/containers/c1", "/api/e/local/containers/c1?env=full"} {
		rec = doReq(h, "GET", path, roTok, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s with ro token: %d", path, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "super=secret") {
			t.Fatalf("GET %s leaked env value to ro token: %s", path, rec.Body.String())
		}
		var ins struct {
			State struct {
				Health struct {
					Status string `json:"Status"`
				} `json:"Health"`
			} `json:"State"`
			HostConfig struct {
				RestartPolicy struct {
					Name string `json:"Name"`
				} `json:"RestartPolicy"`
			} `json:"HostConfig"`
			Config struct {
				Cmd []string `json:"Cmd"`
				Env []string `json:"Env"`
			} `json:"Config"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &ins); err != nil {
			t.Fatal(err)
		}
		if ins.State.Health.Status != "healthy" || ins.HostConfig.RestartPolicy.Name != "unless-stopped" || len(ins.Config.Cmd) != 3 {
			t.Fatalf("inspect fields lost: %+v", ins)
		}
		if !slices.Equal(ins.Config.Env, wantNames) {
			t.Fatalf("GET %s env = %q, want %q", path, ins.Config.Env, wantNames)
		}
	}

	// Null env stays safe.
	if rec = doReq(h, "GET", "/api/e/local/containers/c-null-env", roTok, nil); rec.Code != http.StatusOK {
		t.Fatalf("inspect with null env: got %d (%s)", rec.Code, rec.Body.String())
	}

	// Spec endpoint also strips env values for read-only token.
	rec = doReq(h, "GET", "/api/e/local/containers/c1/spec", roTok, nil)
	var sp struct {
		Env []string `json:"env"`
	}
	json.Unmarshal(rec.Body.Bytes(), &sp)
	if !slices.Equal(sp.Env, wantNames) {
		t.Fatalf("spec with ro token: env = %q, want %q", sp.Env, wantNames)
	}

	// Admin gets full env by default and names only with ?env=names.
	rec = doReq(h, "GET", "/api/e/local/containers/c1", adminTok, nil)
	var adminIns struct {
		Config struct {
			Env []string `json:"Env"`
		} `json:"Config"`
	}
	json.Unmarshal(rec.Body.Bytes(), &adminIns)
	if !slices.Equal(adminIns.Config.Env, wantFull) {
		t.Fatalf("admin inspect default env = %q, want %q", adminIns.Config.Env, wantFull)
	}

	rec = doReq(h, "GET", "/api/e/local/containers/c1?env=names", adminTok, nil)
	adminIns.Config.Env = nil
	json.Unmarshal(rec.Body.Bytes(), &adminIns)
	if !slices.Equal(adminIns.Config.Env, wantNames) {
		t.Fatalf("admin inspect ?env=names env = %q, want %q", adminIns.Config.Env, wantNames)
	}

	rec = doReq(h, "GET", "/api/e/local/containers/c1/spec?env=names", adminTok, nil)
	sp.Env = nil
	json.Unmarshal(rec.Body.Bytes(), &sp)
	if !slices.Equal(sp.Env, wantNames) {
		t.Fatalf("admin spec ?env=names env = %q, want %q", sp.Env, wantNames)
	}

	// Swarm services also strip env values for read-only token and ?env=names.
	for _, path := range []string{"/api/e/local/services", "/api/e/local/services/s1"} {
		rec = doReq(h, "GET", path, roTok, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s with ro token: %d", path, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "secret123") || strings.Contains(rec.Body.String(), "OLD_SECRET=abc") {
			t.Fatalf("GET %s leaked service env value: %s", path, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "API_KEY") {
			t.Fatalf("GET %s missing env name: %s", path, rec.Body.String())
		}
	}

	// 7. Read-only token continues working even when admin token_login is disabled.
	if err := cfg.Update(func(c *config.Config) error { c.Auth.TokenLogin = false; return nil }); err != nil {
		t.Fatal(err)
	}
	if rec = doReq(h, "GET", "/api/me", adminTok, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("admin token when token_login=false: got %d, want 401", rec.Code)
	}
	if rec = doReq(h, "GET", "/api/me", roTok, nil); rec.Code != http.StatusOK {
		t.Fatalf("ro token when token_login=false: got %d, want 200", rec.Code)
	}
	// Re-enable admin token for rotation/revocation tests.
	if err := cfg.Update(func(c *config.Config) error { c.Auth.TokenLogin = true; return nil }); err != nil {
		t.Fatal(err)
	}

	// 8. Login cookie with read-only token works as viewer and is revoked on rotation/revocation.
	rec = doReq(h, "POST", "/api/login", "", []byte(`{"token":"`+roTok+`"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("login with ro token: got %d (%s)", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected session cookie")
	}
	reqWithCookie := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		r.Host = "ducktainer.local:9900"
		r.RemoteAddr = "127.0.0.1:12345"
		for _, ck := range cookies {
			r.AddCookie(ck)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if rec = reqWithCookie("/api/me"); rec.Code != http.StatusOK {
		t.Fatalf("cookie /api/me: got %d", rec.Code)
	}
	if rec = reqWithCookie("/api/e/local/containers/c1/exec"); rec.Code != http.StatusForbidden {
		t.Fatalf("cookie exec with ro token: got %d, want 403", rec.Code)
	}

	// 9. Rotating read-only token invalidates old token and its cookie session.
	rec = doReq(h, "POST", "/api/settings/readonly-token", adminTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate readonly token: got %d", rec.Code)
	}
	var tokResp2 struct {
		Token string `json:"token"`
	}
	json.Unmarshal(rec.Body.Bytes(), &tokResp2)
	if tokResp2.Token == "" || tokResp2.Token == roTok {
		t.Fatalf("expected a new distinct token")
	}
	if rec = doReq(h, "GET", "/api/me", roTok, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old ro token after rotation: got %d, want 401", rec.Code)
	}
	if rec = reqWithCookie("/api/me"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old ro cookie after rotation: got %d, want 401", rec.Code)
	}
	if rec = doReq(h, "GET", "/api/me", tokResp2.Token, nil); rec.Code != http.StatusOK {
		t.Fatalf("new ro token after rotation: got %d, want 200", rec.Code)
	}

	// 10. Revoking read-only token disables it immediately.
	if rec = doReq(h, "DELETE", "/api/settings/readonly-token", adminTok, nil); rec.Code != http.StatusOK {
		t.Fatalf("revoke readonly token: got %d (%s)", rec.Code, rec.Body.String())
	}
	if rec = doReq(h, "GET", "/api/me", tokResp2.Token, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked ro token: got %d, want 401", rec.Code)
	}
}
