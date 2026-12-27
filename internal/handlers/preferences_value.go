package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// settingsError is a refused settings request: a 400 that names the key when
// there is one. It never repeats the value sent.
type settingsError struct{ key, msg string }

func (e *settingsError) Error() string {
	if e.key == "" {
		return e.msg
	}
	return e.key + ": " + e.msg
}

var errInvalidSettingsBody = &settingsError{msg: "invalid request body"}

// respondSettingsError answers 400 for a settingsError and 500 for a failed save.
func respondSettingsError(c *gin.Context, err error) {
	if errors.Is(err, streamer.ErrLoopbackServed) {
		refusal := &settingsError{key: seedTrackersKey, msg: streamer.ErrLoopbackServed.Error()}
		httpshared.RespondErrorFields(c, http.StatusBadRequest, refusal, gin.H{"key": seedTrackersKey, "reason": "loopback_served"})
		return
	}
	var refused *settingsError
	if !errors.As(err, &refused) {
		httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "failed to save config: "+err.Error())
		return
	}
	var fields gin.H
	if refused.key != "" {
		fields = gin.H{"key": refused.key}
	}
	httpshared.RespondErrorFields(c, http.StatusBadRequest, refused, fields)
}

func (p *preference) maxInt() int64 {
	if p.max == 0 {
		return maxPrefInt
	}
	return p.max
}

// typeName is the key's JSON type as the API names it.
func (p *preference) typeName() string {
	switch p.def.(type) {
	case int64:
		return "integer"
	case bool:
		return "boolean"
	case []string:
		return "stringList"
	default:
		return "enum"
	}
}

// get returns the value c stores, as the same type as def.
func (p *preference) get(c *config.Config) any {
	switch f := p.field(c).(type) {
	case *int:
		return int64(*f)
	case *[]string:
		return append([]string{}, *f...)
	case *string:
		if *f == "" {
			return p.def
		}
		return *f
	default:
		return reflect.ValueOf(f).Elem().Interface()
	}
}

// set stores a value returned by decode and returns how to restore the old one.
func (p *preference) set(c *config.Config, v any) (undo func()) {
	f := reflect.ValueOf(p.field(c)).Elem()
	old := reflect.ValueOf(f.Interface())
	f.Set(reflect.ValueOf(v).Convert(f.Type()))
	return func() { f.Set(old) }
}

// decode reads and validates a JSON value for the key. Sending back the current
// value is always accepted: it may be one only the environment or a hand-edited
// file can set, and refusing it would block saving everything else.
func (p *preference) decode(raw json.RawMessage, current any) (any, error) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, &settingsError{p.key, "must not be null"}
	}
	v, err := p.parse(raw)
	if err != nil {
		return nil, err
	}
	if sameValue(v, current) {
		return v, nil
	}
	switch v := v.(type) {
	case int64:
		if v < p.min || v > p.maxInt() {
			return nil, &settingsError{p.key, fmt.Sprintf("must be between %d and %d", p.min, p.maxInt())}
		}
	case string:
		if !slices.Contains(p.options, v) {
			return nil, &settingsError{p.key, "must be one of: " + strings.Join(p.options, ", ")}
		}
	}
	return v, nil
}

func (p *preference) parse(raw json.RawMessage) (any, error) {
	if p.typeName() == "stringList" {
		// A null item would decode as "" and be dropped in silence.
		var items []*string
		if json.Unmarshal(raw, &items) != nil || slices.Contains(items, nil) {
			return nil, &settingsError{p.key, "must be a list of strings"}
		}
		list := make([]string, len(items))
		for i, item := range items {
			list[i] = *item
		}
		return append([]string{}, cleanSeedTrackers(list)...), nil
	}
	v := reflect.New(reflect.TypeOf(p.def))
	if json.Unmarshal(raw, v.Interface()) != nil {
		kind := strings.Replace(p.typeName(), "enum", "string", 1)
		return nil, &settingsError{p.key, "must be of type " + kind}
	}
	return v.Elem().Interface(), nil
}

func sameValue(a, b any) bool { return reflect.DeepEqual(a, b) }
