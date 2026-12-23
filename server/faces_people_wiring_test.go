package main

import (
	"context"
	"testing"
	"time"

	"github.com/lee7282007/rwc/server/faces"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/storage"
)

// The node's faces runtime reads and writes the people the user named in the
// main database: startFaces hands the service the people store and the
// grouper its labels, and a node without one still answers, empty.
func TestStartFacesGivesThePeopleServiceTheUsersStore(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // no rwc-vision: no worker
	cfg, db, _ := mainDBFixture(t, t.TempDir())
	store, err := storage.New(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	users, err := personal.Open(db.SQL())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := users.ApplyPeopleChange(cfg.UserID, time.Date(2026, 10, 4, 8, 0, 0, 0, time.UTC), personal.PeopleChange{
		Kind: "name", Summary: "起名：王秀兰", Upsert: []personal.Person{{ID: "0f6c2b8e-1d4a-4c3b-9e7f-2a5d8c1b6e40", Name: "王秀兰"}}}); err != nil {
		t.Fatal(err)
	}

	t.Run("with the people store", func(t *testing.T) {
		rt := startFaces(context.Background(), cfg, db, store, users, nil, nil)
		if rt == nil {
			t.Fatal("startFaces = nil")
		}
		defer rt.Stop()
		// The status counts people from the view: the named person, no photos yet.
		if st := rt.service().Status(); st.People != 1 || st.Named != 1 {
			t.Fatalf("status people=%d named=%d; want 1 and 1", st.People, st.Named)
		}
		list, err := rt.service().ListPeople(cfg.UserID, false)
		if err != nil || len(list) != 1 || list[0].Name != "王秀兰" || list[0].Photos != 0 {
			t.Fatalf("ListPeople = %+v, %v; want the person named in the main database", list, err)
		}
		if o, err := rt.service().Overview(cfg.UserID); err != nil || o.Undo == nil || o.Undo.Summary != "起名：王秀兰" {
			t.Fatalf("Overview undo = %+v, %v", o.Undo, err)
		}
	})
	t.Run("without one", func(t *testing.T) {
		rt := startFaces(context.Background(), cfg, db, store, nil, nil, nil)
		if rt == nil {
			t.Fatal("startFaces without a people store = nil")
		}
		defer rt.Stop()
		if list, err := rt.service().ListPeople(cfg.UserID, false); err != nil || len(list) != 0 {
			t.Fatalf("without a people store: %+v, %v", list, err)
		}
		if st := rt.service().Status(); st.Named != 0 {
			t.Fatalf("status without a people store = %+v", st)
		}
	})
	// Naming a group writes anchor labels; only a grouper that reads them
	// (Pins) moves the group's faces to the new person.
	t.Run("naming a group re-maps its faces", func(t *testing.T) {
		cfg, db, store, users := grouperNodeFixture(t, false)
		rt := startFaces(context.Background(), cfg, db, store, users, nil, nil)
		if rt == nil {
			t.Fatal("startFaces = nil")
		}
		defer rt.Stop()
		if !grouperClustered(t, cfg.StateDir(), 5*time.Second) {
			t.Fatal("no grouping within 5 s")
		}
		o, err := rt.service().Overview(cfg.UserID)
		if err != nil || len(o.People) != 1 || o.People[0].Named || o.People[0].PhotoCount != 3 {
			t.Fatalf("Overview people = %+v, %v; want the one unnamed group, in 3 photos", o.People, err)
		}
		name := "张伟"
		if _, err := rt.service().Update(cfg.UserID, o.People[0].Key, faces.Update{Name: &name}); err != nil {
			t.Fatal(err)
		}
		list, err := rt.service().ListPeople(cfg.UserID, false)
		if err != nil || len(list) != 1 || list[0].Name != name || list[0].Photos != 3 {
			t.Fatalf("ListPeople = %+v, %v; want 张伟 in the group's 3 photos", list, err)
		}
	})
}
