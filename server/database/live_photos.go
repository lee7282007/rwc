package database

import (
	"strings"

	"github.com/lee7282007/rwc/server/model"
)

// liveSuffix marks the motion half of a Live Photo. The still is stored under
// the phone's asset id and its motion clip under "<assetId>#live".
const liveSuffix = "#live"

// notLiveClause excludes motion clips from listings. A motion clip is not
// standalone media — it is one half of a Live Photo — so showing it as its own
// one-second video clutters the timeline with a near-duplicate of every Live
// Photo.
const notLiveClause = ` AND (client_asset_id IS NULL OR client_asset_id NOT LIKE '%` + liveSuffix + `')`

// liveKey pairs halves of a Live Photo within one account: a phone signed in
// to two accounts in turn backs the same asset up for each.
func liveKey(owner, assetID string) string { return owner + "\x00" + assetID }

// LiveMotionIDsFor maps a still's liveKey to the photo id of its motion
// clip, for the stills given. Used to tell clients which photos can animate.
func (db *DB) LiveMotionIDsFor(clientAssetIDs []string) (map[string]string, error) {
	out := map[string]string{}
	if len(clientAssetIDs) == 0 {
		return out, nil
	}

	// One query for the whole page rather than a lookup per photo.
	placeholders := make([]string, 0, len(clientAssetIDs))
	args := make([]any, 0, len(clientAssetIDs))
	for _, id := range clientAssetIDs {
		if id == "" {
			continue
		}
		placeholders = append(placeholders, "?")
		args = append(args, id+liveSuffix)
	}
	if len(args) == 0 {
		return out, nil
	}

	rows, err := db.conn.Query(
		`SELECT id, client_asset_id, COALESCE(owner_user_id, '') FROM photos WHERE client_asset_id IN (`+
			strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var photoID, motionAssetID, owner string
		if err := rows.Scan(&photoID, &motionAssetID, &owner); err != nil {
			return nil, err
		}
		out[liveKey(owner, strings.TrimSuffix(motionAssetID, liveSuffix))] = photoID
	}
	return out, rows.Err()
}

// AttachLiveMotion fills in LivePhotoID on each still that has a motion clip.
func (db *DB) AttachLiveMotion(photos []*model.Photo) error {
	ids := make([]string, 0, len(photos))
	for _, p := range photos {
		if p.ClientAssetID != "" {
			ids = append(ids, p.ClientAssetID)
		}
	}
	motion, err := db.LiveMotionIDsFor(ids)
	if err != nil || len(motion) == 0 {
		return err
	}
	for _, p := range photos {
		if id, ok := motion[liveKey(p.OwnerUserID, p.ClientAssetID)]; ok {
			p.LivePhotoID = id
		}
	}
	return nil
}
