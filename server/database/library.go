package database

import (
	"sort"

	"github.com/lee7282007/rwc/server/model"
)

// LibraryPhotos returns every photo and video in the library, newest first,
// without Live Photo motion clips (they belong to their still). The AI index
// reads it on each pass and each query; times are compared in Go because the
// stored text carries mixed time zones.
func (db *DB) LibraryPhotos() ([]*model.Photo, error) {
	rows, err := db.conn.Query(`SELECT ` + photoColumns + ` FROM photos WHERE 1=1` + notLiveClause +
		` ORDER BY COALESCE(taken_at, created_at) DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPhotos(rows)
}

// LibraryAlbum is an album as the AI tools list it: one synced from a phone
// (Phone), or one made in RWC. A phone album's ID is "device/local id".
type LibraryAlbum struct {
	ID    string
	Name  string
	Phone bool
	Count int
}

// LibraryAlbums lists both kinds of album with their photo counts, by name.
func (db *DB) LibraryAlbums() ([]LibraryAlbum, error) {
	var out []LibraryAlbum
	rows, err := db.conn.Query(`SELECT a.device_id || '/' || a.local_id, a.name, count(p.photo_id)
		FROM local_albums a
		LEFT JOIN local_album_photos p ON p.device_id = a.device_id AND p.local_album_id = a.local_id
		GROUP BY a.device_id, a.local_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		a := LibraryAlbum{Phone: true}
		if err := rows.Scan(&a.ID, &a.Name, &a.Count); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	rows, err = db.conn.Query(`SELECT s.id, s.name, count(p.photo_id)
		FROM shared_albums s LEFT JOIN shared_album_photos p ON p.album_id = s.id
		GROUP BY s.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a LibraryAlbum
		if err := rows.Scan(&a.ID, &a.Name, &a.Count); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, rows.Err()
}

// AlbumPhotoIDs returns the photos in every album, phone or RWC, whose
// name contains name.
func (db *DB) AlbumPhotoIDs(name string) (map[string]bool, error) {
	like := "%" + escapeLike(name) + "%"
	rows, err := db.conn.Query(`SELECT p.photo_id FROM local_album_photos p
		JOIN local_albums a ON a.device_id = p.device_id AND a.local_id = p.local_album_id
		WHERE a.name LIKE ? ESCAPE '\'
		UNION
		SELECT sp.photo_id FROM shared_album_photos sp JOIN shared_albums s ON s.id = sp.album_id
		WHERE s.name LIKE ? ESCAPE '\'`, like, like)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// SmartAlbumPhotoIDs maps the photos in phone albums named exactly one of names to that album's device id.
func (db *DB) SmartAlbumPhotoIDs(names []string) (map[string]string, error) {
	out := map[string]string{}
	for _, name := range names {
		rows, err := db.conn.Query(`SELECT p.photo_id, a.device_id FROM local_album_photos p
			JOIN local_albums a ON a.device_id = p.device_id AND a.local_id = p.local_album_id
			WHERE a.name = ?`, name)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, device string
			if err := rows.Scan(&id, &device); err != nil {
				rows.Close()
				return nil, err
			}
			out[id] = device
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// PhotoAlbumNames returns the names of the albums, both kinds, holding a photo.
func (db *DB) PhotoAlbumNames(photoID string) ([]string, error) {
	rows, err := db.conn.Query(`SELECT a.name FROM local_album_photos p
		JOIN local_albums a ON a.device_id = p.device_id AND a.local_id = p.local_album_id
		WHERE p.photo_id = ?
		UNION
		SELECT s.name FROM shared_album_photos sp JOIN shared_albums s ON s.id = sp.album_id
		WHERE sp.photo_id = ?`, photoID, photoID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	sort.Strings(out)
	return out, rows.Err()
}

// TranscriptProgress counts the library's videos and how many of them have a
// finished transcript (heard, silent, or without an audio track).
func (db *DB) TranscriptProgress() (done, total int, err error) {
	err = db.conn.QueryRow(`SELECT count(*), COALESCE(sum(t.status IN (?, ?, ?)), 0)
		FROM photos p LEFT JOIN transcripts t ON t.kind = ? AND t.media_id = p.id
		WHERE p.mime_type LIKE 'video/%'`+notLiveClause,
		model.TranscriptDone, model.TranscriptNoSpeech, model.TranscriptNoAudio, model.TranscriptVideo).Scan(&total, &done)
	return done, total, err
}
