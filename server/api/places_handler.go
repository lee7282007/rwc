//go:build !lite

package api

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
)

// Places returns geotagged photos clustered onto a grid, for the map view.
//
// `cell` is the grid size in degrees; the client scales it with map zoom so a
// world view shows a few pins and a street view shows many.
func (h *PhotoHandler) Places(c *gin.Context) {
	cell := 0.05
	if v := c.Query("cell"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 && f <= 90 {
			cell = f
		}
	}

	places, err := h.db.ListPlaces(listScope(c, h.nodeUserID()), cell)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "list places failed"})
		return
	}

	located, err := h.db.CountPhotosWithLocation()
	if err != nil {
		located = 0
	}

	c.JSON(http.StatusOK, gin.H{
		"places": places,
		// So the UI can say "12475 张有位置信息" without a second request.
		"located_total": located,
		"cell":          cell,
	})
}

// PhotosInBounds lists the photos inside a map viewport or a clicked cluster.
func (h *PhotoHandler) PhotosInBounds(c *gin.Context) {
	parse := func(name string) (float64, bool) {
		f, err := strconv.ParseFloat(c.Query(name), 64)
		return f, err == nil
	}
	minLat, ok1 := parse("min_lat")
	maxLat, ok2 := parse("max_lat")
	minLon, ok3 := parse("min_lon")
	maxLon, ok4 := parse("max_lon")
	if !ok1 || !ok2 || !ok3 || !ok4 {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "min_lat, max_lat, min_lon and max_lon are required"})
		return
	}
	// Tolerate a box given corner-first rather than min-first.
	if minLat > maxLat {
		minLat, maxLat = maxLat, minLat
	}
	if minLon > maxLon {
		minLon, maxLon = maxLon, minLon
	}

	limit := 0
	if v := c.Query("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}

	photos, err := h.db.ListPhotosInBounds(listScope(c, h.nodeUserID()), minLat, maxLat, minLon, maxLon, limit)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "list failed"})
		return
	}
	if photos == nil {
		photos = nil
	}
	c.JSON(http.StatusOK, gin.H{"photos": photos, "total": len(photos)})
}
