package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"

	"ducktainer/internal/config"
)

// Scopes a scoped API token can carry. Exec, files:write, delete and
// config:write are powerful: they are never part of the default set.
const (
	ScopeRead       = "containers:read"
	ScopeLifecycle  = "containers:lifecycle"
	ScopeLogs       = "containers:logs"
	ScopeRecreate   = "containers:recreate"
	ScopeDelete     = "containers:delete"
	ScopeExec       = "containers:exec"
	ScopeFilesRead  = "files:read"
	ScopeFilesWrite = "files:write"
	ScopeConfig     = "config:write"
	ScopeResources  = "resources:read"
)

var allScopes = []string{ScopeRead, ScopeLifecycle, ScopeLogs, ScopeRecreate, ScopeDelete, ScopeExec, ScopeFilesRead, ScopeFilesWrite, ScopeConfig, ScopeResources}

// DefaultScopes is what a token gets when none are requested.
var DefaultScopes = []string{ScopeRead}

// ValidScope reports whether s is a known scope.
func ValidScope(s string) bool { return slices.Contains(allScopes, s) }

// routeScopes maps the route pattern (as in r.Pattern, without the
// /api/e/{ep} prefix) to the scope that allows it. Routes that are not
// listed are closed to scoped tokens.
var routeScopes = map[string]string{
	"GET /info":                       ScopeRead,
	"GET /df":                         ScopeRead,
	"GET /containers":                 ScopeRead,
	"GET /containers/{id}":            ScopeRead,
	"GET /containers/{id}/spec":       ScopeRead,
	"GET /containers/{id}/stats":      ScopeRead,
	"GET /containers/{id}/top":        ScopeRead,
	"GET /containers/{id}/logs":       ScopeLogs,
	"GET /containers/{id}/exec":       ScopeExec,
	"GET /containers/{id}/files":      ScopeFilesRead,
	"GET /containers/{id}/download":   ScopeFilesRead,
	"DELETE /containers/{id}":         ScopeDelete,
	"POST /containers/{id}/recreate":  ScopeRecreate,
	"POST /containers/{id}/update":    ScopeConfig,
	"POST /containers/{id}/rename":    ScopeConfig,
	"POST /containers/{id}/duplicate": ScopeConfig,
	"GET /images":                     ScopeResources,
	"GET /networks":                   ScopeResources,
	"GET /volumes":                    ScopeResources,
	"GET /stacks":                     ScopeResources,
	"GET /services":                   ScopeResources,
	"GET /nodes":                      ScopeResources,
	"GET /swarm":                      ScopeResources,
}

var lifecycleActions = []string{"start", "stop", "restart", "kill", "pause", "unpause"}

// scopeFor returns the scope a request needs, and whether it is aimed at a
// single container ({id}).
func scopeFor(r *http.Request) (scope string, perContainer bool, ok bool) {
	p := r.Pattern
	i := strings.Index(p, "/api/e/{ep}")
	if i < 0 {
		return "", false, false
	}
	method := p[:strings.Index(p, " ")]
	rest := p[i+len("/api/e/{ep}"):]
	if strings.HasPrefix(rest, "/containers/{id}/action/") {
		if method == http.MethodPost && slices.Contains(lifecycleActions, r.PathValue("action")) {
			return ScopeLifecycle, true, true
		}
		return "", false, false
	}
	scope, ok = routeScopes[method+" "+rest]
	return scope, strings.HasPrefix(rest, "/containers/{id}"), ok
}

// authorizeToken enforces scope, endpoint and container limits of a scoped
// token. It may wrap w (to filter the container list), so it returns the
// writer the handler must use and a func to call after it returns.
func (s *Server) authorizeToken(w http.ResponseWriter, r *http.Request, t *config.APIToken) (http.ResponseWriter, func(), error) {
	noop := func() {}
	scope, perContainer, ok := scopeFor(r)
	if !ok {
		return w, noop, herr(http.StatusForbidden, "token %q cannot use this endpoint", t.Name)
	}
	if !slices.Contains(t.Scopes, scope) {
		return w, noop, herr(http.StatusForbidden, "token %q lacks the scope %s", t.Name, scope)
	}
	ep := r.PathValue("ep")
	if len(t.Endpoints) > 0 && !slices.Contains(t.Endpoints, ep) {
		return w, noop, herr(http.StatusForbidden, "token %q cannot use the endpoint %s", t.Name, ep)
	}
	if len(t.Containers) == 0 {
		return w, noop, nil
	}
	if strings.HasSuffix(r.Pattern, "/api/e/{ep}/containers") {
		fw := &listFilter{ResponseWriter: w, limits: t.Containers}
		return fw, fw.finish, nil
	}
	if !perContainer {
		if strings.HasSuffix(r.Pattern, "/info") {
			return w, noop, nil
		}
		return w, noop, herr(http.StatusForbidden, "token %q is limited to some containers", t.Name)
	}
	c, err := s.Client(ep)
	if err != nil {
		return w, noop, err
	}
	var info struct {
		Name   string
		Config struct{ Labels map[string]string }
	}
	if err := c.Get(r.Context(), "/containers/"+url.PathEscape(r.PathValue("id"))+"/json", nil, &info); err != nil {
		return w, noop, herr(http.StatusForbidden, "token %q cannot use this container", t.Name)
	}
	if !containerMatches(t.Containers, info.Name, info.Config.Labels) {
		return w, noop, herr(http.StatusForbidden, "token %q cannot use this container", t.Name)
	}
	return w, noop, nil
}

// containerMatches: limits are name globs, or "key" / "key=value" labels.
func containerMatches(limits []string, name string, labels map[string]string) bool {
	name = strings.TrimPrefix(name, "/")
	for _, l := range limits {
		if k, v, isLabel := strings.Cut(strings.TrimPrefix(l, "label:"), "="); strings.HasPrefix(l, "label:") {
			if lv, has := labels[k]; has && (!isLabel || lv == v) {
				return true
			}
			continue
		}
		if m, _ := path.Match(l, name); m {
			return true
		}
	}
	return false
}

// listFilter buffers the container list and keeps only what the token may see.
type listFilter struct {
	http.ResponseWriter
	limits []string
	buf    bytes.Buffer
	status int
}

func (f *listFilter) WriteHeader(code int)        { f.status = code }
func (f *listFilter) Write(b []byte) (int, error) { return f.buf.Write(b) }

func (f *listFilter) finish() {
	if f.status != 0 && f.status != http.StatusOK {
		f.ResponseWriter.WriteHeader(f.status)
		f.ResponseWriter.Write(f.buf.Bytes())
		return
	}
	var list []map[string]any
	if json.Unmarshal(f.buf.Bytes(), &list) != nil {
		f.ResponseWriter.Write([]byte("[]"))
		return
	}
	out := []map[string]any{}
	for _, c := range list {
		name := ""
		if ns, _ := c["Names"].([]any); len(ns) > 0 {
			name, _ = ns[0].(string)
		}
		labels := map[string]string{}
		if lm, _ := c["Labels"].(map[string]any); lm != nil {
			for k, v := range lm {
				labels[k], _ = v.(string)
			}
		}
		if containerMatches(f.limits, name, labels) {
			out = append(out, c)
		}
	}
	f.ResponseWriter.Header().Set("Content-Type", "application/json")
	json.NewEncoder(f.ResponseWriter).Encode(out)
}
