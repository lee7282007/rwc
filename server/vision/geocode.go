package vision

import (
	"context"
	"encoding/json"
	"errors"
)

// Place is one position's names as the geocoder gave them.
type Place struct {
	Key      string
	Country  string
	Province string
	City     string
	District string
	Name     string
	POI      []string
}

// ErrThrottled means the geocoder refused for now (rate limit, or no
// network); the caller pauses and retries without counting a failure.
var ErrThrottled = errors.New("vision: geocoder throttled")

// GeocodeResult is one position's outcome: a Place, or Err.
type GeocodeResult struct {
	Place
	Err error
}

// Geocoder turns positions ("lat,lon") into place names.
type Geocoder interface {
	Geocode(ctx context.Context, keys []string) (map[string]GeocodeResult, error)
}

// Geocode runs `rwc-vision geocode` over keys.
func (t Tool) Geocode(ctx context.Context, keys []string) (map[string]GeocodeResult, error) {
	out, err := t.run(ctx, append([]string{"geocode"}, keys...)...)
	if err != nil {
		return nil, err
	}
	found := map[string]GeocodeResult{}
	err = eachLine(out, func(line []byte) {
		var r struct {
			Key      string   `json:"key"`
			OK       bool     `json:"ok"`
			Error    string   `json:"error"`
			Country  string   `json:"country"`
			Province string   `json:"province"`
			City     string   `json:"city"`
			District string   `json:"district"`
			Name     string   `json:"name"`
			POI      []string `json:"poi"`
		}
		if json.Unmarshal(line, &r) != nil || r.Key == "" {
			return
		}
		res := GeocodeResult{Place: Place{Key: r.Key, Country: r.Country, Province: r.Province, City: r.City,
			District: r.District, Name: r.Name, POI: r.POI}}
		switch {
		case r.Error == "throttled":
			res.Err = ErrThrottled
		case !r.OK:
			res.Err = errors.New(r.Error)
		}
		found[r.Key] = res
	})
	return found, err
}
