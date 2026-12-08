package fakeserver

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
)

type Server struct {
	*httptest.Server

	mu         sync.Mutex
	NeedsSetup bool
	Password   string
	SetupToken string
	LocalAuth  bool
	Logins     int
	Setups     int
	Refreshes  int
	Items      map[int]jsonv.Object
	NextID     int
	Allowed    map[string]bool
	Requests   []string
	ExpiresAt  string
}

func New() *Server {
	s := &Server{
		Password:   "Sup3rSecretPw",
		SetupToken: "setup-token",
		LocalAuth:  true,
		Items:      map[int]jsonv.Object{},
		NextID:     1,
		ExpiresAt:  "2099-01-01T00:00:00.000Z",
		Allowed:    map[string]bool{"name": true, "host": true, "port": true, "password": true},
	}
	s.Server = httptest.NewServer(http.HandlerFunc(s.handle))
	return s
}

func writeJSON(w http.ResponseWriter, status int, body jsonv.Value) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(jsonv.Marshal(body))
}

func message(status int, text string) jsonv.Object {
	return jsonv.Object{"statusCode": jsonv.Number(status), "message": jsonv.String(text)}
}

func (s *Server) SetNeedsSetup(v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.NeedsSetup = v
}

func (s *Server) Snapshot() map[int]jsonv.Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[int]jsonv.Object{}
	for id, item := range s.Items {
		out[id] = jsonv.Clone(item).(jsonv.Object)
	}
	return out
}

func (s *Server) Seed(item jsonv.Object) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.NextID
	s.NextID++
	item["id"] = jsonv.Number(id)
	s.Items[id] = item
	return id
}

func (s *Server) Counts() (logins, setups, refreshes int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Logins, s.Setups, s.Refreshes
}

func (s *Server) RequestLog() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.Requests...)
}

func decode(r *http.Request) jsonv.Object {
	data, _ := io.ReadAll(r.Body)
	v, err := jsonv.Parse(data)
	if err != nil {
		return jsonv.Object{}
	}
	obj, _ := v.(jsonv.Object)
	return obj
}

func (s *Server) auth(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("Authorization") != "Bearer token-ok" {
		writeJSON(w, http.StatusUnauthorized, message(401, "Unauthorized"))
		return false
	}
	return true
}

func (s *Server) tokenReply(w http.ResponseWriter, status int) {
	http.SetCookie(w, &http.Cookie{Name: "refresh_token", Value: "refresh-ok", Path: "/api/v1/auth"})
	writeJSON(w, status, jsonv.Object{
		"accessToken":          jsonv.String("token-ok"),
		"accessTokenExpiresAt": jsonv.String(s.ExpiresAt),
		"user":                 jsonv.Object{"id": jsonv.Number(1)},
	})
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Requests = append(s.Requests, r.Method+" "+r.URL.Path)
	path := strings.TrimPrefix(r.URL.Path, "/api/v1")
	switch {
	case path == "/health":
		writeJSON(w, http.StatusOK, jsonv.Object{"status": jsonv.String("ok")})
	case path == "/auth/login-options":
		writeJSON(w, http.StatusOK, jsonv.Object{"passwordLoginEnabled": jsonv.Bool(s.LocalAuth)})
	case path == "/auth/setup-status":
		writeJSON(w, http.StatusOK, jsonv.Object{"needsSetup": jsonv.Bool(s.NeedsSetup)})
	case path == "/auth/setup" && r.Method == http.MethodPost:
		s.setup(w, r)
	case path == "/auth/login" && r.Method == http.MethodPost:
		s.Logins++
		body := decode(r)
		if body["password"] != jsonv.String(s.Password) || s.NeedsSetup {
			writeJSON(w, http.StatusUnauthorized, message(401, "Invalid credentials"))
			return
		}
		s.tokenReply(w, http.StatusOK)
	case path == "/auth/refresh":
		s.Refreshes++
		s.tokenReply(w, http.StatusOK)
	case path == "/app-info":
		if s.auth(w, r) {
			writeJSON(w, http.StatusOK, jsonv.Object{"version": jsonv.String("v3.12.0")})
		}
	case path == "/auth/me":
		if s.auth(w, r) {
			writeJSON(w, http.StatusOK, jsonv.Object{"id": jsonv.Number(1)})
		}
	case strings.HasPrefix(path, "/items"):
		if s.auth(w, r) {
			s.items(w, r, strings.TrimPrefix(path, "/items"))
		}
	default:
		writeJSON(w, http.StatusNotFound, message(404, "not found"))
	}
}

func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	if !s.NeedsSetup {
		writeJSON(w, http.StatusConflict, message(409, "Setup already completed"))
		return
	}
	if r.Header.Get("X-Setup-Token") != s.SetupToken {
		writeJSON(w, http.StatusForbidden, message(403, "Invalid setup token"))
		return
	}
	body := decode(r)
	if pw, ok := body["password"].(jsonv.String); ok {
		s.Password = string(pw)
	}
	s.NeedsSetup = false
	s.Setups++
	s.tokenReply(w, http.StatusCreated)
}

func (s *Server) whitelist(body jsonv.Object) jsonv.Array {
	var problems jsonv.Array
	for _, k := range jsonv.Keys(body) {
		if !s.Allowed[k] {
			problems = append(problems, jsonv.String(fmt.Sprintf("property %s should not exist", k)))
		}
	}
	return problems
}

func (s *Server) listItems() jsonv.Array {
	ids := make([]int, 0, len(s.Items))
	for id := range s.Items {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	list := jsonv.Array{}
	for _, id := range ids {
		item := jsonv.Object{}
		for k, v := range s.Items[id] {
			if k != "password" {
				item[k] = v
			}
		}
		item["hasPassword"] = jsonv.Bool(s.Items[id]["password"] != nil)
		list = append(list, item)
	}
	return list
}

func (s *Server) items(w http.ResponseWriter, r *http.Request, rest string) {
	if rest == "" {
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, s.listItems())
		case http.MethodPost:
			body := decode(r)
			if problems := s.whitelist(body); len(problems) > 0 {
				writeJSON(w, http.StatusBadRequest, jsonv.Object{"statusCode": jsonv.Number(400), "message": problems})
				return
			}
			id := s.NextID
			s.NextID++
			body["id"] = jsonv.Number(id)
			s.Items[id] = body
			writeJSON(w, http.StatusCreated, body)
		}
		return
	}
	id, err := strconv.Atoi(strings.TrimPrefix(rest, "/"))
	item, ok := s.Items[id]
	if err != nil || !ok {
		writeJSON(w, http.StatusNotFound, message(404, "not found"))
		return
	}
	switch r.Method {
	case http.MethodPut:
		body := decode(r)
		if problems := s.whitelist(body); len(problems) > 0 {
			writeJSON(w, http.StatusBadRequest, jsonv.Object{"statusCode": jsonv.Number(400), "message": problems})
			return
		}
		for k, v := range body {
			item[k] = v
		}
		writeJSON(w, http.StatusOK, item)
	case http.MethodDelete:
		delete(s.Items, id)
		w.WriteHeader(http.StatusNoContent)
	default:
		writeJSON(w, http.StatusMethodNotAllowed, message(405, "method not allowed"))
	}
}
