package vision

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestGeocodeParsesPlacesAndThrottling(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "rwc-vision")
	script := `#!/bin/sh
[ "$1" = "geocode" ] || exit 2
echo '{"key":"34.995,135.785","ok":true,"country":"日本","province":"京都府","city":"京都市","district":"东山区","name":"清水寺","poi":["清水寺"]}'
echo '{"key":"0.500,0.500","ok":true,"country":"","province":"","city":"","district":"","name":"","poi":[]}'
echo '{"key":"39.999,116.276","ok":false,"error":"throttled"}'
echo '{"key":"1.000,1.000","ok":false,"error":"geocoder exploded"}'
`
	if err := os.WriteFile(bin, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	got, err := Tool{Bin: bin}.Geocode(context.Background(), []string{"34.995,135.785", "0.500,0.500", "39.999,116.276", "1.000,1.000"})
	if err != nil {
		t.Fatal(err)
	}
	if r := got["34.995,135.785"]; r.Err != nil || r.City != "京都市" || r.POI[0] != "清水寺" {
		t.Fatalf("kyoto = %+v", r)
	}
	if r := got["0.500,0.500"]; r.Err != nil || r.Country != "" {
		t.Fatalf("open sea = %+v, want a result with no names", r)
	}
	if r := got["39.999,116.276"]; !errors.Is(r.Err, ErrThrottled) {
		t.Fatalf("throttled = %+v", r)
	}
	if r := got["1.000,1.000"]; r.Err == nil || errors.Is(r.Err, ErrThrottled) {
		t.Fatalf("failure = %+v, want a plain error", r)
	}
}

// Asks Apple for a real place; opt-in because it needs the network.
func TestToolGeocodesAKnownPlace(t *testing.T) {
	if os.Getenv("RWC_GEOCODE_TEST") == "" {
		t.Skip("set RWC_GEOCODE_TEST=1 to call Apple's geocoder")
	}
	bin, _ := filepath.Abs("../../app/server_binaries/rwc-vision")
	got, err := Tool{Bin: bin}.Geocode(context.Background(), []string{"34.9949,135.7850"})
	if err != nil {
		t.Fatal(err)
	}
	if r := got["34.9949,135.7850"]; r.Err != nil || r.Country != "日本" {
		t.Fatalf("Kiyomizu-dera = %+v", r)
	}
}
