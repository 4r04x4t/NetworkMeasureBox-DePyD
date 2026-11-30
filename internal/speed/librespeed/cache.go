package librespeed

import (
	"bytes"
	"encoding/json"
	"errors"
	"time"
)

// Cache ages (Python nmb/speed/iperf_directory.py 211-260: 24 h fresh, 30 days stale fallback).
const (
	cacheFresh = 24 * time.Hour
	cacheStale = 30 * 24 * time.Hour
)

// Store keeps the cached list between runs (the product passes a statefile-backed store,
// librespeed_servers.json, atomic replace). Load's ok false means no cache.
type Store interface {
	Load() (b []byte, ok bool)
	Save(b []byte) error
}

// cacheFile is the stored form: the fetch time (wall clock, Unix seconds), the source URL and
// the list body as fetched (re-parsed with ParseList on every read).
type cacheFile struct {
	Fetched int64           `json:"fetched_unix"`
	Source  string          `json:"source"`
	List    json.RawMessage `json:"list"`
}

// cached is a read cache.
type cached struct {
	fetched time.Time
	source  string
	servers []Server
}

var errCache = errors.New("librespeed: cache refused")

// ParseCache reads a cache file with the same checks as the network list.
func ParseCache(b []byte) (cached, error) {
	if len(b) > 2*MaxListBytes {
		return cached{}, errCache
	}
	var f cacheFile
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil || f.Fetched <= 0 || len(f.Source) > maxURL || !asciiVisible(f.Source) {
		return cached{}, errCache
	}
	list, _, err := ParseList(f.List)
	if err != nil {
		return cached{}, errCache
	}
	return cached{fetched: time.Unix(f.Fetched, 0).UTC(), source: f.Source, servers: list}, nil
}

// encodeCache writes the stored form.
func encodeCache(fetched time.Time, source string, body []byte) ([]byte, error) {
	return json.Marshal(cacheFile{Fetched: fetched.Unix(), Source: source, List: body})
}

// age is the cache's age at now; a fetch time in the future is not fresh (the clock was
// wrong at one of the two times): it reads as stale but usable.
func (c cached) age(now time.Time) (fresh, usable bool) {
	d := now.Sub(c.fetched)
	if d < 0 {
		return false, -d <= cacheStale
	}
	return d <= cacheFresh, d <= cacheStale
}
