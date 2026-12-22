package handlers

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/ai"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/watchlist"
)

type watchlistInput struct {
	Query         string `json:"query"`
	Category      string `json:"category"`
	MinSeeders    int    `json:"minSeeders"`
	NtfyTopic     string `json:"ntfyTopic"`
	SchedKind     string `json:"schedKind"`    // interval | daily | weekly (empty → interval)
	SchedMinutes  int    `json:"schedMinutes"` // interval: every N minutes (<= 0 → server default)
	SchedWeekday  int    `json:"schedWeekday"` // weekly: 0=Sunday … 6=Saturday
	SchedHour     int    `json:"schedHour"`    // daily/weekly
	SchedMinute   int    `json:"schedMinute"`  // daily/weekly
	AutoDownload  bool   `json:"autoDownload"`
	MinResolution string `json:"minResolution"`
	MaxSizeBytes  int64  `json:"maxSizeBytes"`
	Codec         string `json:"codec"`
}

func (in watchlistInput) params() watchlist.Params {
	return watchlist.Params{
		Query:      in.Query,
		Category:   in.Category,
		MinSeeders: in.MinSeeders,
		NtfyTopic:  in.NtfyTopic,
		Schedule: watchlist.Schedule{
			Kind:    in.SchedKind,
			Minutes: in.SchedMinutes,
			Weekday: in.SchedWeekday,
			Hour:    in.SchedHour,
			Minute:  in.SchedMinute,
		},
		AutoDownload:  in.AutoDownload,
		MinResolution: in.MinResolution,
		MaxSizeBytes:  in.MaxSizeBytes,
		Codec:         in.Codec,
	}
}

// WatchlistKicker triggers an immediate background check of one watchlist —
// implemented by *watchlist.Worker (nil-safe by design).
type WatchlistKicker interface {
	Kick(id int)
}

// WatchlistList — GET /api/watchlists
func WatchlistList(s *watchlist.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, _, _ := auth.UserIDFromCtx(c)
		list, err := s.List(c.Request.Context(), userID)
		if httpshared.AbortIfClientGone(c, err) {
			return
		}
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, list)
	}
}

// WatchlistCreate — POST /api/watchlists. On success the worker is kicked so
// the first check runs right away instead of waiting for the schedule.
func WatchlistCreate(s *watchlist.Store, k WatchlistKicker) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, _, _ := auth.UserIDFromCtx(c)
		var in watchlistInput
		if err := c.BindJSON(&in); err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		w, err := s.Create(c.Request.Context(), userID, in.params())
		if err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		if k != nil {
			k.Kick(w.ID)
		}
		c.JSON(http.StatusOK, w)
	}
}

// WatchlistUpdate — PUT /api/watchlists/:id. An edit that needs a new baseline
// kicks the worker: until it is taken nothing new is found, which on a weekly
// schedule would be a week of silence.
func WatchlistUpdate(s *watchlist.Store, k WatchlistKicker) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, _, _ := auth.UserIDFromCtx(c)
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrInvalidID)
			return
		}
		var in watchlistInput
		if err := c.BindJSON(&in); err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		if err := s.Update(c.Request.Context(), userID, id, in.params()); err != nil {
			httpshared.RespondError(c, http.StatusNotFound, err)
			return
		}
		if k != nil {
			if w, err := s.Get(c.Request.Context(), userID, id); err == nil && w.LastChecked.IsZero() {
				k.Kick(id)
			}
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	}
}

// WatchlistDelete — DELETE /api/watchlists/:id
func WatchlistDelete(s *watchlist.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, _, _ := auth.UserIDFromCtx(c)
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrInvalidID)
			return
		}
		if err := s.Delete(c.Request.Context(), userID, id); err != nil {
			httpshared.RespondError(c, http.StatusNotFound, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "deleted"})
	}
}

// scheduleParseTimeout caps the AI round-trip for one free-text phrase — same
// order as the title-identify budget (~25s walks 2-3 chain slots comfortably).
const scheduleParseTimeout = 25 * time.Second

// WatchlistScheduleParse — POST /api/watchlists/schedule/parse. Converts a
// free-text phrase ("every monday at 9am") into a normalized Schedule via the AI
// chain. Returns the same schedKind/schedMinutes/... JSON shape the watchlist
// CRUD uses; the human-readable confirmation lives in the frontend summary.
// client == nil means AI is disabled (ai.New returned nil) → 503.
const maxScheduleTextLen = 500

func WatchlistScheduleParse(client *ai.Client) gin.HandlerFunc {
	return func(c *gin.Context) {
		if client == nil {
			// code distinguishes "AI not configured" (frontend hides the field)
			// from a transient chain failure below (frontend keeps it).
			httpshared.RespondErrorMessageFields(c, http.StatusServiceUnavailable, "ai unavailable", gin.H{"code": "ai_disabled"})
			return
		}
		var in struct {
			Text string `json:"text"`
		}
		if err := c.BindJSON(&in); err != nil || strings.TrimSpace(in.Text) == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "empty text")
			return
		}
		text := strings.TrimSpace(in.Text)
		if len(text) > maxScheduleTextLen {
			// Bounded prompt: an authenticated user must not relay megabytes to
			// the AI provider (token cost / latency).
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "text too long")
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), scheduleParseTimeout)
		defer cancel()
		res, err := client.ParseSchedule(ctx, text)
		if err != nil {
			if errors.Is(err, ai.ErrInvalidSchedule) {
				httpshared.RespondErrorMessage(c, http.StatusUnprocessableEntity, "could not interpret the text as a schedule")
				return
			}
			httpshared.RespondErrorMessageFields(c, http.StatusServiceUnavailable, "ai unavailable", gin.H{"code": "ai_transient"})
			return
		}
		sched := watchlist.Schedule{
			Kind:    res.Kind,
			Minutes: res.Minutes,
			Weekday: res.Weekday,
			Hour:    res.Hour,
			Minute:  res.Minute,
		}.Normalized()
		c.JSON(http.StatusOK, sched)
	}
}

// WatchlistHits — GET /api/watchlists/:id/hits
func WatchlistHits(s *watchlist.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, _, _ := auth.UserIDFromCtx(c)
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrInvalidID)
			return
		}
		limit := 50
		if l := c.Query("limit"); l != "" {
			if n, err := strconv.Atoi(l); err == nil && n > 0 {
				limit = n
			}
		}
		hits, err := s.Hits(c.Request.Context(), userID, id, limit)
		if httpshared.AbortIfClientGone(c, err) {
			return
		}
		if err != nil {
			httpshared.RespondError(c, http.StatusNotFound, err)
			return
		}
		c.JSON(http.StatusOK, hits)
	}
}
