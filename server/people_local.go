//go:build !lite

package main

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/faces"
	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/model"
)

// addPeopleRoutes serves the desktop 人物 page and the face-index delete on
// the loopback server. Every route is loopbackOnly; hostGuard covers the mux.
// Every call acts as the node's account, rt.service().Owner().
func addPeopleRoutes(mux *http.ServeMux, rt *facesRuntime) {
	addPeoplePageRoutes(mux, rt)
	svc := rt.service()
	peopleRoute(mux, "POST /faces/index/delete", func(w http.ResponseWriter, r *http.Request) {
		res, err := svc.DeleteIndex(r.Context())
		if err != nil {
			writePeopleError(w, err)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "drive_copies_removed": res.DriveCopiesRemoved})
	})
}

// peopleRoute registers h for pattern, loopback-only; an internal error h
// reports through writePeopleError is logged with pattern.
func peopleRoute(mux *http.ServeMux, pattern string, h http.HandlerFunc) {
	mux.HandleFunc(pattern, loopbackOnly(func(w http.ResponseWriter, r *http.Request) {
		h(routeWriter{ResponseWriter: w, route: pattern}, r)
	}))
}

// routeWriter carries the route pattern to writePeopleError's log line.
type routeWriter struct {
	http.ResponseWriter
	route string
}

// withFacesStatus adds "faces" (Status JSON) to a /library/status payload and appends its waiting reasons, skipping ones already present.
func withFacesStatus(payload map[string]any, rt *facesRuntime) map[string]any {
	svc := rt.service()
	if svc == nil {
		return payload
	}
	st := svc.Status()
	payload["faces"] = st
	waiting, _ := payload["waiting"].([]string)
	seen := map[string]bool{}
	for _, w := range waiting {
		seen[w] = true
	}
	for _, w := range st.Waiting {
		if !seen[w] {
			seen[w] = true
			waiting = append(waiting, w)
		}
	}
	if waiting == nil {
		waiting = []string{}
	}
	payload["waiting"] = waiting
	return payload
}

// writePeopleError maps faces refusals to their codes and HTTP statuses;
// anything else is 500 and logged with the route, never with the request.
func writePeopleError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, faces.ErrNotFound):
		writePeopleCode(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, faces.ErrNoContact):
		writePeopleCode(w, http.StatusNotFound, "contact_not_found", err.Error())
	case errors.Is(err, faces.ErrNoPreview):
		writePeopleCode(w, http.StatusNotFound, "no_preview", err.Error())
	case errors.Is(err, faces.ErrMergeCycle), errors.Is(err, faces.ErrNotMerged), errors.Is(err, faces.ErrNothingToUndo):
		writePeopleCode(w, http.StatusConflict, "conflict", err.Error())
	case errors.Is(err, faces.ErrNotReady):
		writePeopleCode(w, http.StatusConflict, "not_ready", err.Error())
	case errors.Is(err, faces.ErrLinkedElsewhere):
		writePeopleCode(w, http.StatusConflict, "linked_elsewhere", err.Error())
	case errors.Is(err, faces.ErrSelfAccount):
		writePeopleCode(w, http.StatusConflict, "self_account", err.Error())
	case errors.Is(err, library.ErrStorageUnavailable):
		writePeopleCode(w, http.StatusServiceUnavailable, "unavailable", "移动硬盘未连接")
	case faces.IsRefusal(err):
		// ErrBadName, ErrBadAliases, ErrNoFaces, ErrSamePerson, ErrBadBox, ErrBadLinkKind.
		writePeopleCode(w, http.StatusBadRequest, "bad_request", err.Error())
	default:
		route := "?"
		if rw, ok := w.(routeWriter); ok {
			route = rw.route
		}
		log.Printf("people: %s: %v", route, err)
		writePeopleCode(w, http.StatusInternalServerError, "internal", "出错了，详见节点日志")
	}
}

// writePeopleCode writes a people error: {"error":"<code>","message":"<Chinese>"}.
func writePeopleCode(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code, "message": message})
}

// peopleBodyLimit caps a people request's JSON body (contract §9.3).
const peopleBodyLimit = 1 << 20

// peopleBadRequest is the message of a 400 for a body or a query parameter
// the people routes cannot read.
const peopleBadRequest = "请求格式不对"

// addPeoplePageRoutes serves the desktop 人物 page (contract §9.3): Go 1.22
// method patterns, each registered through peopleRoute (loopbackOnly, and a
// 500 is logged with its pattern; hostGuard covers the mux). Every call acts
// as the service's owner (D25); a write answers {"key","summary"}.
func addPeoplePageRoutes(mux *http.ServeMux, rt *facesRuntime) {
	svc := rt.service()
	wrote := func(w http.ResponseWriter, res faces.WriteResult, err error) {
		if err != nil {
			writePeopleError(w, err)
			return
		}
		writeJSON(w, res)
	}

	peopleRoute(mux, "GET /people", func(w http.ResponseWriter, r *http.Request) {
		ov, err := svc.Overview(svc.Owner())
		if err != nil {
			writePeopleError(w, err)
			return
		}
		writeJSON(w, ov)
	})
	peopleRoute(mux, "GET /people/contacts", func(w http.ResponseWriter, r *http.Request) {
		cs, err := svc.SearchContacts(svc.Owner(), r.URL.Query().Get("q"))
		if err != nil {
			writePeopleError(w, err)
			return
		}
		writeJSON(w, map[string]any{
			"phone":  map[string]any{"available": cs.PhoneAvailable, "results": cs.Phone},
			"wechat": map[string]any{"available": cs.WechatAvailable, "results": cs.Wechat},
		})
	})
	peopleRoute(mux, "GET /people/crop", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		box, ok := parseCropBox(q.Get("box"))
		if !ok {
			writePeopleError(w, faces.ErrBadBox)
			return
		}
		size, ok := peopleQueryInt(q.Get("size"))
		if !ok {
			writePeopleBadRequest(w)
			return
		}
		jpeg, err := svc.Crop(q.Get("photo"), box, size)
		if err != nil {
			writePeopleError(w, err)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "private, max-age=3600")
		_, _ = w.Write(jpeg)
	})
	peopleRoute(mux, "POST /people/undo", func(w http.ResponseWriter, r *http.Request) {
		summary, err := svc.Undo(svc.Owner())
		if err != nil {
			writePeopleError(w, err)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "summary": summary})
	})
	peopleRoute(mux, "POST /people/me-prompt", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Key    string `json:"key"`
			Answer string `json:"answer"`
		}
		if !readPeopleBody(w, r, &req) {
			return
		}
		if req.Key == "" || (req.Answer != "yes" && req.Answer != "no") {
			writePeopleBadRequest(w)
			return
		}
		if err := svc.AnswerMePrompt(svc.Owner(), req.Key, req.Answer == "yes"); err != nil {
			writePeopleError(w, err)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	})
	peopleRoute(mux, "GET /people/{key}", func(w http.ResponseWriter, r *http.Request) {
		d, err := svc.Detail(svc.Owner(), r.PathValue("key"))
		if err != nil {
			writePeopleError(w, err)
			return
		}
		writeJSON(w, d)
	})
	peopleRoute(mux, "GET /people/{key}/faces", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		offset, okOffset := peopleQueryInt(q.Get("offset"))
		limit, okLimit := peopleQueryInt(q.Get("limit"))
		if !okOffset || !okLimit {
			writePeopleBadRequest(w)
			return
		}
		list, total, err := svc.PersonFaces(svc.Owner(), r.PathValue("key"), offset, limit)
		if err != nil {
			writePeopleError(w, err)
			return
		}
		if list == nil {
			list = []faces.FaceRef{}
		}
		writeJSON(w, map[string]any{"faces": list, "total": total})
	})
	peopleRoute(mux, "GET /people/{key}/photos", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		var before time.Time
		if s := q.Get("before"); s != "" {
			t, err := time.Parse(time.RFC3339, s)
			if err != nil {
				writePeopleBadRequest(w)
				return
			}
			before = t
		}
		limit, ok := peopleQueryInt(q.Get("limit"))
		if !ok {
			writePeopleBadRequest(w)
			return
		}
		photos, total, err := svc.PersonPhotos(svc.Owner(), r.PathValue("key"), before, q.Get("before_id"), limit)
		if err != nil {
			writePeopleError(w, err)
			return
		}
		if photos == nil {
			photos = []*model.Photo{}
		}
		writeJSON(w, map[string]any{"photos": photos, "total": total})
	})
	peopleRoute(mux, "PUT /people/{key}", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name    *string   `json:"name"`
			Aliases *[]string `json:"aliases"`
			Hidden  *bool     `json:"hidden"`
			IsMe    *bool     `json:"is_me"`
		}
		if !readPeopleBody(w, r, &req) {
			return
		}
		if req.Name == nil && req.Aliases == nil && req.Hidden == nil && req.IsMe == nil {
			writePeopleBadRequest(w)
			return
		}
		res, err := svc.Update(svc.Owner(), r.PathValue("key"),
			faces.Update{Name: req.Name, Aliases: req.Aliases, Hidden: req.Hidden, IsMe: req.IsMe})
		wrote(w, res, err)
	})
	peopleRoute(mux, "POST /people/{key}/merge", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Into string `json:"into"`
		}
		if !readPeopleBody(w, r, &req) {
			return
		}
		if req.Into == "" {
			writePeopleBadRequest(w)
			return
		}
		res, err := svc.Merge(svc.Owner(), r.PathValue("key"), req.Into)
		wrote(w, res, err)
	})
	peopleRoute(mux, "POST /people/{key}/unmerge", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			From string `json:"from"`
		}
		if !readPeopleBody(w, r, &req) {
			return
		}
		if req.From == "" {
			writePeopleBadRequest(w)
			return
		}
		res, err := svc.Unmerge(svc.Owner(), r.PathValue("key"), req.From)
		wrote(w, res, err)
	})
	peopleRoute(mux, "POST /people/{key}/remove", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Faces []faces.FaceRef `json:"faces"`
		}
		if !readPeopleBody(w, r, &req) {
			return
		}
		res, err := svc.RemoveFaces(svc.Owner(), r.PathValue("key"), req.Faces)
		wrote(w, res, err)
	})
	peopleRoute(mux, "POST /people/{key}/split", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Faces []faces.FaceRef `json:"faces"`
		}
		if !readPeopleBody(w, r, &req) {
			return
		}
		res, err := svc.SplitFaces(svc.Owner(), r.PathValue("key"), req.Faces)
		wrote(w, res, err)
	})
	// link serves the three contact writes: each reads {"kind","ref"}.
	link := func(write func(owner, key string, l faces.LinkRef) (faces.WriteResult, error)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Kind string `json:"kind"`
				Ref  string `json:"ref"`
			}
			if !readPeopleBody(w, r, &req) {
				return
			}
			res, err := write(svc.Owner(), r.PathValue("key"), faces.LinkRef{Kind: req.Kind, Ref: strings.TrimSpace(req.Ref)})
			wrote(w, res, err)
		}
	}
	peopleRoute(mux, "POST /people/{key}/link", link(svc.Link))
	peopleRoute(mux, "POST /people/{key}/unlink", link(svc.Unlink))
	peopleRoute(mux, "POST /people/{key}/reject-link", link(svc.RejectLink))
}

// readPeopleBody decodes a JSON body of at most peopleBodyLimit bytes into v;
// otherwise it answers 400 bad_request and returns false.
func readPeopleBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, peopleBodyLimit)).Decode(v); err != nil {
		writePeopleBadRequest(w)
		return false
	}
	return true
}

// writePeopleBadRequest answers 400 {"error":"bad_request","message":…} for
// a body or parameter the routes cannot read (contract §9.2).
func writePeopleBadRequest(w http.ResponseWriter) {
	writePeopleCode(w, http.StatusBadRequest, "bad_request", peopleBadRequest)
}

// peopleQueryInt reads an optional integer query value; "" is 0.
func peopleQueryInt(s string) (int, bool) {
	if s == "" {
		return 0, true
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}

// parseCropBox reads the crop route's box=<x>,<y>,<w>,<h>.
func parseCropBox(s string) (grouping.Box, bool) {
	parts := strings.Split(s, ",")
	if len(parts) != 4 {
		return grouping.Box{}, false
	}
	var v [4]float64
	for i, p := range parts {
		f, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil {
			return grouping.Box{}, false
		}
		v[i] = f
	}
	return grouping.Box{X: v[0], Y: v[1], W: v[2], H: v[3]}, true
}
