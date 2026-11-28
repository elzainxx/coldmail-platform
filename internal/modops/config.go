package modops

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"strconv"
	"strings"

	"github.com/coldmail-platform/platform/internal/modclient"
)

// ConfigEntry is one config dial of a module (module 2 has 62, module 3 90): its current value, the module's default, the type word the module validates against and the module's one-line
// description. Value and Default are the module's JSON exactly as it holds them (a number, a string, a boolean, an object or an array): the platform passes a value through only after the module
// has validated it, and judges none of them itself. The internal/admin package decides what an audit row and a response may show of a value whose name says it is a secret.
type ConfigEntry struct {
	Key         string          `json:"key"`
	Value       json.RawMessage `json:"value"`
	Default     json.RawMessage `json:"default_value"`
	ValueType   string          `json:"value_type"`
	Description string          `json:"description"`
	UpdatedAt   string          `json:"updated_at,omitempty"`
}

var configEntryShape = modclient.Object(
	modclient.Req("key", modclient.Str),
	modclient.Req("value", modclient.Any.OrNull()),
	modclient.Req("default_value", modclient.Any.OrNull()),
	modclient.Req("value_type", modclient.Str),
	modclient.Opt("description", modclient.Str.OrNull()),
	modclient.Opt("updated_at", modclient.Str.OrNull()),
)

type wireConfig struct {
	Key         string          `json:"key"`
	Value       json.RawMessage `json:"value"`
	Default     json.RawMessage `json:"default_value"`
	ValueType   string          `json:"value_type"`
	Description *string         `json:"description"`
	UpdatedAt   *string         `json:"updated_at"`
}

func (o *Ops) entry(w wireConfig) (ConfigEntry, *Error) {
	if !ValidKey(w.Key) || !identifier.MatchString(w.ValueType) || len(w.Value) > maxConfigValueBytes || len(w.Default) > maxConfigValueBytes {
		return ConfigEntry{}, newError(o.module, ReasonFailed)
	}
	e := ConfigEntry{Key: w.Key, Value: compact(w.Value), Default: compact(w.Default), ValueType: w.ValueType, UpdatedAt: stamp(w.UpdatedAt)}
	if w.Description != nil {
		e.Description = cleanText(*w.Description, 500)
	}
	return e, nil
}

// compact is the JSON without insignificant white space (a copy).
func compact(raw json.RawMessage) json.RawMessage {
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		return json.RawMessage("null")
	}
	return b.Bytes()
}

// Config lists every dial of the module (GET /v1/admin/config: not paginated), ordered by key as the module orders them.
func (o *Ops) Config(ctx context.Context) ([]ConfigEntry, error) {
	resp, e := o.call(ctx, modclient.Request{Route: o.route("config.list"), Method: http.MethodGet, Path: "/v1/admin/config", Idempotent: true}, false)
	if e != nil {
		return nil, e
	}
	var w struct {
		Items []wireConfig `json:"items"`
	}
	if e := o.decode(resp, &w, modclient.Object(modclient.Req("items", modclient.ArrayOf(configEntryShape)))); e != nil {
		return nil, e
	}
	if len(w.Items) > maxConfigEntries {
		return nil, newError(o.module, ReasonFailed)
	}
	out := make([]ConfigEntry, 0, len(w.Items))
	seen := map[string]bool{}
	for _, it := range w.Items {
		en, e := o.entry(it)
		if e != nil || seen[en.Key] {
			return nil, newError(o.module, ReasonFailed)
		}
		seen[en.Key] = true
		out = append(out, en)
	}
	return out, nil
}

// GetConfig reads one dial (GET /v1/admin/config/{key}).
func (o *Ops) GetConfig(ctx context.Context, key string) (ConfigEntry, error) {
	if !ValidKey(key) {
		return ConfigEntry{}, newError(o.module, ReasonNotFound)
	}
	en, e := o.getConfig(ctx, key)
	if e != nil { // a nil *Error must not become a non-nil error
		return ConfigEntry{}, e
	}
	return en, nil
}

func (o *Ops) getConfig(ctx context.Context, key string) (ConfigEntry, *Error) {
	resp, e := o.call(ctx, modclient.Request{Route: o.route("config.get"), Method: http.MethodGet, Path: "/v1/admin/config/" + key, Idempotent: true}, true)
	if e != nil {
		return ConfigEntry{}, e
	}
	var w wireConfig
	if e := o.decode(resp, &w, configEntryShape); e != nil {
		return ConfigEntry{}, e
	}
	en, e := o.entry(w)
	if e != nil {
		return ConfigEntry{}, e
	}
	if en.Key != key {
		return ConfigEntry{}, newError(o.module, ReasonFailed)
	}
	return en, nil
}

// SetConfig writes one dial (PUT /v1/admin/config/{key} with {value}) and VERIFIES it: the dial is read again with a GET and the answer is a success only if the value read back equals the value
// sent (decision 15: a change is read back before anyone says it took effect). value is any JSON the module wants for that dial (a scalar, an object or an array); the module validates its type, its
// bounds and the ordering rules between dials, and what it refuses comes back as ReasonInvalid (a refusal of an ordering rule names the dial itself with the word "ordering").
//
// A write the module acknowledged whose read back differs, or could not be made, is a failure marked Unverified: the module may hold the new value, the old one or another.
func (o *Ops) SetConfig(ctx context.Context, key string, value json.RawMessage) (ConfigEntry, error) {
	if !ValidKey(key) {
		return ConfigEntry{}, newError(o.module, ReasonNotFound)
	}
	if len(value) == 0 || len(value) > maxConfigValueBytes || !json.Valid(value) {
		return ConfigEntry{}, invalid(o.module, "value", "malformed")
	}
	// A dial set to the same value twice is the same state, so the client may retry after a lost answer.
	_, e := o.call(ctx, modclient.Request{Route: o.route("config.update"), Method: http.MethodPut, Path: "/v1/admin/config/" + key, Body: struct {
		Value json.RawMessage `json:"value"`
	}{value}, Idempotent: true}, true)
	if e != nil {
		if e.ordering {
			e.Fields = []FieldIssue{{Field: key, Why: "ordering"}}
		}
		return ConfigEntry{}, e
	}
	back, e := o.getConfig(ctx, key)
	if e != nil {
		e.Unverified = true
		return ConfigEntry{}, e
	}
	if !jsonEqual(value, back.Value) {
		e := newError(o.module, ReasonFailed)
		e.Unverified = true
		return ConfigEntry{}, e
	}
	return back, nil
}

// jsonEqual reports whether two JSON documents hold the same value: objects without regard to key order, numbers by their numeric value (1, 1.0 and 1e0 are one number), everything else exactly.
func jsonEqual(a, b json.RawMessage) bool {
	va, ok := decodeNumbers(a)
	if !ok {
		return false
	}
	vb, ok := decodeNumbers(b)
	if !ok {
		return false
	}
	return valuesEqual(va, vb)
}

func decodeNumbers(raw json.RawMessage) (any, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, false
	}
	return v, true
}

// maxExponent bounds the exponent of a number that is compared by value: big.Rat would build 10 to that power, so a document with 1e999999999 in it must not be parsed at all (two such
// numbers are equal only when written the same).
const maxExponent = 300

func numbersEqual(x, y string) bool {
	if x == y {
		return true
	}
	for _, s := range []string{x, y} {
		if len(s) > 400 {
			return false
		}
		if i := strings.IndexAny(s, "eE"); i >= 0 {
			n, err := strconv.Atoi(strings.TrimPrefix(s[i+1:], "+"))
			if err != nil || n > maxExponent || n < -maxExponent {
				return false
			}
		}
	}
	rx, okx := new(big.Rat).SetString(x)
	ry, oky := new(big.Rat).SetString(y)
	return okx && oky && rx.Cmp(ry) == 0
}

func valuesEqual(a, b any) bool {
	switch x := a.(type) {
	case nil:
		return b == nil
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	case string:
		y, ok := b.(string)
		return ok && x == y
	case json.Number:
		y, ok := b.(json.Number)
		if !ok {
			return false
		}
		return numbersEqual(x.String(), y.String())
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !valuesEqual(x[i], y[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, vx := range x {
			vy, ok := y[k]
			if !ok || !valuesEqual(vx, vy) {
				return false
			}
		}
		return true
	}
	return false
}
