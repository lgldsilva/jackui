package handlers

import (
	"cmp"
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/cast"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
)

// Registration of the TVs of "play on a TV" (administrators only).

// CastAdminList handles GET /api/admin/cast/devices.
func CastAdminList(h *Cast) gin.HandlerFunc {
	return func(c *gin.Context) {
		if h == nil {
			c.JSON(http.StatusOK, gin.H{"enabled": false, "devices": []cast.Device{}})
			return
		}
		list, err := h.Store.List(c.Request.Context())
		if err != nil {
			castFailed(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"enabled": true, "devices": list})
	}
}

const maxCastName = 80

type castDeviceBody struct {
	Name     string `json:"name"`
	Location string `json:"location"`
	Users    []int  `json:"users"`
	// Verify reads the TV again, approving what is at its address; the TV
	// already approved is looked for on the other ports first.
	Verify bool `json:"verify"`
}

// CastAdminSave handles POST /api/admin/cast/devices and PUT .../:id. A new
// address (or verify) is read and its identity approved; otherwise the TV is
// not contacted, so access can be taken away while it is off.
func CastAdminSave(h *Cast) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := castDeviceID(c)
		if !ok {
			return
		}
		var body castDeviceBody
		if err := c.ShouldBindJSON(&body); err != nil || len(body.Name) > maxCastName {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid request")
			return
		}
		saved, err := h.saveDevice(c.Request.Context(), id, body)
		if err != nil {
			castFailed(c, err)
			return
		}
		c.JSON(http.StatusOK, saved)
	}
}

func (h *Cast) saveDevice(ctx context.Context, id int64, body castDeviceBody) (cast.Device, error) {
	var before cast.Device
	var err error
	if id != 0 {
		if before, err = h.Store.Get(ctx, id); err != nil {
			return cast.Device{}, err
		}
	}
	location := strings.TrimSpace(body.Location)
	if id != 0 && location == before.Location && !body.Verify {
		before.Name = cmp.Or(strings.TrimSpace(body.Name), before.Name)
		before.Users = append([]int{}, body.Users...)
		return h.Store.Save(ctx, before)
	}
	host, err := h.Client.Host(location)
	if err != nil {
		return cast.Device{}, err
	}
	var found cast.Endpoint
	if id != 0 && location == before.Location {
		found, location, err = h.Client.Find(ctx, before) // it may only have changed ports
	} else {
		found, err = h.Client.Describe(ctx, location)
	}
	if err != nil {
		return cast.Device{}, err
	}
	name := cmp.Or(strings.TrimSpace(body.Name), truncateRunes(found.Name, maxCastName), host)
	saved, err := h.Store.Save(ctx, cast.Device{ID: id, Name: name, Location: location, Host: host, UDN: found.UDN, Users: append([]int{}, body.Users...)})
	if err != nil {
		return cast.Device{}, err
	}
	if id != 0 && (before.Host != saved.Host || before.UDN != saved.UDN) {
		h.Manager.EndDevice(id) // another TV now: nothing keeps playing on the old one
	}
	return saved, nil
}

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// castDeviceID reads :id; 0 when the route has none.
func castDeviceID(c *gin.Context) (int64, bool) {
	raw := c.Param("id")
	if raw == "" {
		return 0, true
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrInvalidID)
		return 0, false
	}
	return id, true
}

// CastAdminDelete handles DELETE /api/admin/cast/devices/:id.
func CastAdminDelete(h *Cast) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := castDeviceID(c)
		if !ok {
			return
		}
		if err := h.Store.Delete(c.Request.Context(), id); err != nil {
			castFailed(c, err)
			return
		}
		h.Manager.EndDevice(id)
		c.Status(http.StatusNoContent)
		c.Writer.WriteHeaderNow()
	}
}
