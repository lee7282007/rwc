package library

import (
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/lee7282007/rwc/server/model"
)

var (
	// ErrNotAIAlbum refuses a change to an album the AI did not make.
	ErrNotAIAlbum = errors.New("只能修改 AI 自己建的相册；手机同步的相册和你手动建的相册不能改")
	// ErrAlbumNotFound means no album has that id or name.
	ErrAlbumNotFound = errors.New("找不到这个相册")
	// ErrEmptyAlbumName refuses an empty or blank album name.
	ErrEmptyAlbumName = errors.New("相册名不能为空")
	// ErrPhotoNotFound refuses a photo id that is not in the library. Wrapped
	// with the id via fmt.Errorf("%w：%q", ErrPhotoNotFound, id).
	ErrPhotoNotFound = errors.New("找不到照片")
	// ErrAlbumNameTaken refuses creating an album whose name is already used
	// by another album, phone-synced or RWC.
	ErrAlbumNameTaken = errors.New("换个名字，或用 add_to_album 往 AI 建的相册里加")
	// ErrAmbiguousAlbum means more than one AI-made album shares the given
	// name, so a name alone cannot pick one.
	ErrAmbiguousAlbum = errors.New("有多个同名的 AI 相册，请用 id")
)

// IsRefusal reports whether err is one of the organize tools' expected
// refusals -- a validation the caller can react to and retry differently --
// as opposed to a system fault (I/O, database) that should propagate as a
// real error instead of being shown as ordinary tool text.
func IsRefusal(err error) bool {
	for _, sentinel := range []error{ErrNotAIAlbum, ErrAlbumNotFound, ErrEmptyAlbumName, ErrPhotoNotFound, ErrAlbumNameTaken, ErrAmbiguousAlbum} {
		if errors.Is(err, sentinel) {
			return true
		}
	}
	return false
}

// aiCreator marks albums and photos the AI added.
const aiCreator = "ai-assistant"

// checkPhotos makes sure every id is a photo in the library.
func (s *Service) checkPhotos(ids []string) error {
	for _, id := range ids {
		p, err := s.db.GetPhoto(id)
		if err != nil {
			return err
		}
		if p == nil {
			return fmt.Errorf("%w：%q", ErrPhotoNotFound, id)
		}
	}
	return nil
}

// nameTaken reports whether name exactly matches an existing album, phone or
// RWC.
func (s *Service) nameTaken(name string) (bool, error) {
	albums, err := s.Albums()
	if err != nil {
		return false, err
	}
	for _, a := range albums {
		if a.Name == name {
			return true, nil
		}
	}
	return false, nil
}

// CreateAlbum makes a RWC album holding photoIDs, owned by the node's
// owner so the apps show it, and records it as the AI's. It returns the id.
//
// The id is marked as the AI's before the album is created: if marking
// fails, nothing is created. A marker left behind for an album whose
// creation then failed is harmless (Albums only marks albums that actually
// exist). If adding the photos then fails, the album itself was already
// created and marked as the AI's, so the caller can recover it (by name, or
// by listing albums) and retry with AddToAlbum -- the error is returned as
// is, not treated as a refusal.
func (s *Service) CreateAlbum(name string, photoIDs []string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", ErrEmptyAlbumName
	}
	taken, err := s.nameTaken(name)
	if err != nil {
		return "", err
	}
	if taken {
		return "", fmt.Errorf("已有同名相册「%s」，%w", name, ErrAlbumNameTaken)
	}
	if err := s.checkPhotos(photoIDs); err != nil {
		return "", err
	}
	id := uuid.New().String()
	if err := s.index.markAIAlbum(id); err != nil {
		return "", err
	}
	if err := s.db.CreateAlbum(&model.SharedAlbum{ID: id, Name: name, CreatedBy: aiCreator, OwnerUserID: s.owner}); err != nil {
		return "", err
	}
	if len(photoIDs) > 0 {
		if err := s.db.AddPhotosToAlbum(id, photoIDs, aiCreator); err != nil {
			return "", err
		}
	}
	return id, nil
}

// aiAlbum finds an album by id or exact name and makes sure the AI made it.
// An exact id match wins outright. Otherwise every album with an exact name
// match is considered (shared_albums.name is not unique): none found is
// ErrAlbumNotFound, none of them the AI's is ErrNotAIAlbum, more than one of
// them the AI's is ErrAmbiguousAlbum, and exactly one of them the AI's is
// used.
func (s *Service) aiAlbum(album string) (string, error) {
	albums, err := s.Albums()
	if err != nil {
		return "", err
	}
	for _, a := range albums {
		if a.ID == album {
			if a.ByAI {
				return a.ID, nil
			}
			return "", ErrNotAIAlbum
		}
	}
	var named []Album
	for _, a := range albums {
		if a.Name == album {
			named = append(named, a)
		}
	}
	if len(named) == 0 {
		return "", ErrAlbumNotFound
	}
	var mine []Album
	for _, a := range named {
		if a.ByAI {
			mine = append(mine, a)
		}
	}
	switch len(mine) {
	case 0:
		return "", ErrNotAIAlbum
	case 1:
		return mine[0].ID, nil
	default:
		ids := make([]string, len(mine))
		for i, a := range mine {
			ids[i] = a.ID
		}
		return "", fmt.Errorf("%w：%s", ErrAmbiguousAlbum, strings.Join(ids, "、"))
	}
}

// AddToAlbum puts photos into an album the AI made; it returns how many.
func (s *Service) AddToAlbum(album string, photoIDs []string) (int, error) {
	id, err := s.aiAlbum(album)
	if err != nil {
		return 0, err
	}
	if len(photoIDs) == 0 {
		return 0, nil
	}
	if err := s.checkPhotos(photoIDs); err != nil {
		return 0, err
	}
	return len(photoIDs), s.db.AddPhotosToAlbum(id, photoIDs, aiCreator)
}

// RemoveFromAlbum takes photos out of an album the AI made (the photos stay
// in the library); it returns how many.
func (s *Service) RemoveFromAlbum(album string, photoIDs []string) (int, error) {
	id, err := s.aiAlbum(album)
	if err != nil {
		return 0, err
	}
	for _, pid := range photoIDs {
		if err := s.db.RemovePhotoFromAlbum(id, pid); err != nil {
			return 0, err
		}
	}
	return len(photoIDs), nil
}
