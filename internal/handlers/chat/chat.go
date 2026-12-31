package chat

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/ai"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
)

const (
	// MaxBodyBytes bounds POST /api/chat/interpret payloads.
	MaxBodyBytes = 4096

	maxMessageRunes = 500
)

type interpretRequest struct {
	Message  string           `json:"message"`
	Previous *ai.ChatPrevious `json:"previous,omitempty"`
}

// HasFreeSlot reports whether client currently exposes at least one Free slot.
func HasFreeSlot(client *ai.Client) bool {
	for _, s := range client.Slots() {
		if s.Free {
			return true
		}
	}
	return false
}

// Available reports whether chat interpretation is enabled on this node.
func Available(flagEnabled, authEnabled bool, client *ai.Client) bool {
	return flagEnabled && authEnabled && HasFreeSlot(client)
}

// Handler serves POST /api/chat/interpret with per-user rate limits.
type Handler struct {
	client      *ai.Client
	flagEnabled func() bool
	limiter     *Limiter
}

// NewHandler constructs a chat Handler. flagEnabled returns whether
// JACKUI_CHAT_ENABLED and auth are both enabled on this node.
func NewHandler(client *ai.Client, flagEnabled func() bool) *Handler {
	return &Handler{
		client:      client,
		flagEnabled: flagEnabled,
		limiter:     NewLimiter(),
	}
}

// Interpret returns the Gin handler for POST /api/chat/interpret.
func (h *Handler) Interpret() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !h.available() {
			httpshared.RespondErrorMessage(c, http.StatusNotFound, "chat not available")
			return
		}
		uid, _, ok := auth.UserIDFromCtx(c)
		if !ok || uid <= 0 {
			httpshared.RespondErrorMessage(c, http.StatusUnauthorized, "authentication required")
			return
		}
		msg, prev, status, errMsg := decodeInterpretRequest(c.Request.Body, time.Now().Year())
		if status != 0 {
			httpshared.RespondErrorMessage(c, status, errMsg)
			return
		}
		release, retryAfter, admitted := h.limiter.Acquire(uid)
		if !admitted {
			SetRetryAfter(c, retryAfter)
			httpshared.RespondErrorMessage(c, http.StatusTooManyRequests, "chat rate limit exceeded")
			return
		}
		defer release()

		res, err := h.client.Interpret(c.Request.Context(), msg, prev)
		if err != nil {
			respondInterpretError(c, err)
			return
		}
		c.JSON(http.StatusOK, res)
	}
}

func (h *Handler) available() bool {
	if h == nil || h.flagEnabled == nil {
		return false
	}
	return h.flagEnabled() && HasFreeSlot(h.client)
}

func decodeInterpretRequest(body io.Reader, nowYear int) (string, *ai.ChatPrevious, int, string) {
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()

	var req interpretRequest
	if err := dec.Decode(&req); err != nil {
		st, msg := decodeErrStatus(err)
		return "", nil, st, msg
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		st, msg := decodeErrStatus(err)
		return "", nil, st, msg
	}

	msg := strings.TrimSpace(req.Message)
	if n := utf8.RuneCountInString(msg); n < 1 || n > maxMessageRunes {
		return "", nil, http.StatusBadRequest, "message must have 1 to 500 characters"
	}
	if req.Previous == nil {
		return msg, nil, 0, ""
	}
	prev, ok := ai.NormalizePrevious(req.Previous, nowYear)
	if !ok {
		return "", nil, http.StatusBadRequest, "invalid previous intent"
	}
	return msg, &prev, 0, ""
}

func decodeErrStatus(err error) (int, string) {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		return http.StatusRequestEntityTooLarge, "request body too large"
	}
	return http.StatusBadRequest, "invalid request body"
}

func respondInterpretError(c *gin.Context, err error) {
	// Never attach raw provider errors to Gin context, responses, or logs.
	switch {
	case errors.Is(err, ai.ErrNoFreeSlot):
		httpshared.RespondErrorMessage(c, http.StatusNotFound, "chat not available")
	case errors.Is(err, ai.ErrInterpretBusy):
		httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, "chat is busy, try again")
	default:
		httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, "chat unavailable")
	}
}

// SetRetryAfter tells a rate-limited client how long to wait, in whole seconds.
func SetRetryAfter(c *gin.Context, wait time.Duration) {
	secs := int(math.Ceil(wait.Seconds()))
	if secs < 1 {
		secs = 1
	}
	c.Header("Retry-After", strconv.Itoa(secs))
}
