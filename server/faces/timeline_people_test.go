package faces

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/lee7282007/rwc/server/personal"
)

func TestNamedPeopleByPhotoListsNamedPeopleAndMe(t *testing.T) {
	fx := newPeopleFixture(t)
	me := strings.TrimPrefix(fx.pin(t, 'A', personal.Person{IsMe: true}, "me", "设为我：未命名 #"+pfItoa(fx.group(t, 'A'))), "p-")
	mom := strings.TrimPrefix(fx.pin(t, 'B', personal.Person{Name: "测试妈妈"}, "name", "起名：测试妈妈"), "p-")
	got, err := fx.svc.NamedPeopleByPhoto(pfOwner)
	if err != nil {
		t.Fatal(err)
	}
	both := []string{me, mom}
	slices.Sort(both)
	for i, id := range fx.photos['a'] {
		want := []string{me}
		if i < 3 {
			want = both // B is in A's first three shots
		}
		if !slices.Equal(got[id], want) {
			t.Errorf("a%d = %v, want %v", i, got[id], want)
		}
	}
	for _, id := range fx.photos['b'] {
		if !slices.Equal(got[id], []string{mom}) {
			t.Errorf("%s = %v, want only the named person", id, got[id])
		}
	}
	// D is hidden and named (李雷, through E merged into it): every photo of D
	// and of E reads as D, the canonical person.
	for _, letter := range []byte{'d', 'e'} {
		for _, id := range fx.photos[letter] {
			if !slices.Equal(got[id], []string{pfPersonD}) {
				t.Errorf("%c photo %s = %v, want the canonical hidden person %s", letter, id, got[id], pfPersonD)
			}
		}
	}
	// C and F are unnamed groups: their photos are absent.
	for _, letter := range []byte{'c', 'f'} {
		for _, id := range fx.photos[letter] {
			if ids, ok := got[id]; ok {
				t.Errorf("unnamed %c photo %s = %v, want absent", letter, id, ids)
			}
		}
	}
	if _, err := fx.svc.NamedPeopleByPhoto(pfOther); !errors.Is(err, ErrOtherAccount) {
		t.Errorf("another owner: err = %v, want ErrOtherAccount", err)
	}
}

func TestNamedPeopleByPhotoWithoutAPeopleStore(t *testing.T) {
	fx := newPeopleFixture(t)
	svc := NewService(ServiceConfig{Index: fx.idx, Library: fx.db, Files: fx.files, Owner: pfOwner,
		Home: fx.svc.c.Home, Info: DefaultInfo, Enabled: true, StateDir: t.TempDir()})
	got, err := svc.NamedPeopleByPhoto(pfOwner)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("NamedPeopleByPhoto without people = %v, %v; want an empty map", got, err)
	}
}
