package library

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/vision"
)

// geocodeBatch is how many positions one run of the helper looks up; the
// helper spaces them 0.5 s apart.
const geocodeBatch = 20

// geocodeRunTimeout bounds one run of the helper; a run that overruns fails
// as a whole and charges no place.
const geocodeRunTimeout = 5 * time.Minute

// GeocodeWorker names every position photos were taken at.
type GeocodeWorker struct {
	index      *Index
	photos     Photos
	geocoder   vision.Geocoder
	pause      time.Duration // wait after the geocoder refuses
	runTimeout time.Duration // longest one run of the helper may take
}

func NewGeocodeWorker(index *Index, photos Photos, geocoder vision.Geocoder) *GeocodeWorker {
	return &GeocodeWorker{index: index, photos: photos, geocoder: geocoder, pause: time.Minute, runTimeout: geocodeRunTimeout}
}

// pendingKeys lists the positions still to name, those of the newest photos
// first.
func (w *GeocodeWorker) pendingKeys() ([]string, error) {
	photos, err := w.photos.LibraryPhotos()
	if err != nil {
		return nil, err
	}
	newestFirst(photos)
	settled, err := w.index.settledPlaces()
	if err != nil {
		return nil, err
	}
	var keys []string
	seen := map[string]bool{}
	for _, p := range photos {
		key, ok := PlaceKey(p.Latitude, p.Longitude)
		if !ok || seen[key] || settled[key] {
			continue
		}
		seen[key] = true
		keys = append(keys, key)
	}
	return keys, nil
}

// RunOnce names one batch of positions and reports how many it finished. It
// returns vision.ErrThrottled when the geocoder refused, so the caller pauses.
// A run that fails as a whole (including one that overruns its deadline)
// returns the error and charges no place.
func (w *GeocodeWorker) RunOnce(ctx context.Context) (int, error) {
	keys, err := w.pendingKeys()
	if err != nil || len(keys) == 0 {
		return 0, err
	}
	if len(keys) > geocodeBatch {
		keys = keys[:geocodeBatch]
	}
	runCtx, cancel := context.WithTimeout(ctx, w.runTimeout)
	defer cancel()
	found, err := w.geocoder.Geocode(runCtx, keys)
	if err != nil {
		return 0, err
	}
	finished, throttled := 0, false
	for _, key := range keys {
		r, ok := found[key]
		switch {
		case !ok:
			err = w.index.FailPlace(key, "地名工具没有返回结果")
		case errors.Is(r.Err, vision.ErrThrottled):
			throttled = true
			continue
		case r.Err != nil:
			err = w.index.FailPlace(key, r.Err.Error())
		default:
			err = w.index.SavePlace(Place{Key: key, Country: r.Country, Province: r.Province, City: r.City,
				District: r.District, Name: r.Name, POI: strings.Join(r.POI, "、")})
		}
		if err != nil {
			return finished, err
		}
		finished++
	}
	if throttled {
		return finished, vision.ErrThrottled
	}
	return finished, nil
}

// Run keeps naming positions while any are waiting, pausing when the geocoder
// refuses, then checks again every idle interval, until ctx is cancelled.
func (w *GeocodeWorker) Run(ctx context.Context, idle time.Duration) {
	for {
		n, err := w.RunOnce(ctx)
		wait := idle
		switch {
		case errors.Is(err, vision.ErrThrottled):
			wait = w.pause
		case err != nil && ctx.Err() == nil:
			log.Printf("library: place names: %v", err)
		case n > 0:
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}
