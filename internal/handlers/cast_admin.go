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
	Name string `json:"name"`
	// Location is left out when it was not edited: the TV may have been found
	// on another port since the client read it.
	Location string `json:"location"`
	Users    []int  `json:"users"`
	// Version is the one the edited registration came with. Without it (an
	// older page) nobody can tell what the edit is based on: refused.
	Version string `json:"version"`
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
		if before, err = h.Store.GetWithUsers(ctx, id); err != nil {
			return cast.Device{}, err
		}
		if body.Version != before.Version { // Update holds it to before
			return cast.Device{}, cast.ErrChanged
		}
	}
	location := cmp.Or(strings.TrimSpace(body.Location), before.Location)
	kept := id != 0 && location == before.Location
	want := cast.Device{Name: strings.TrimSpace(body.Name), Location: location, Host: before.Host, UDN: before.UDN, Users: append([]int{}, body.Users...)}
	if kept && !body.Verify {
		want.Name = cmp.Or(want.Name, before.Name)
		return h.Store.Update(ctx, before, want)
	}
	if want.Host, err = h.Client.Host(location); err != nil {
		return cast.Device{}, err
	}
	var found cast.Endpoint
	if kept {
		found, want.Location, err = h.Client.Find(ctx, before) // it may only have changed ports
	} else {
		found, err = h.Client.Describe(ctx, location)
	}
	if err != nil {
		return cast.Device{}, err
	}
	want.Name = cmp.Or(want.Name, truncateRunes(found.Name, maxCastName), want.Host)
	want.UDN = found.UDN
	if id == 0 {
		return h.Store.Create(ctx, want)
	}
	saved, err := h.Store.Update(ctx, before, want)
	if err != nil {
		return cast.Device{}, err
	}
	if before.Host != saved.Host || before.UDN != saved.UDN {
		h.Manager.EndDevice(id) // another TV now: nothing keeps playing on the old one
	} else {
		h.Manager.Redirect(saved, found.ControlURL)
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
