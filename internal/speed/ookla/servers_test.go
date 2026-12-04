//go:build !router

package ookla

import (
	"strconv"
	"strings"
	"testing"
)

func TestParseServers(t *testing.T) {
	good := `{"type":"serverList","servers":[{"id":2265,"host":"h","port":8080,"name":"SzemerNet","location":"Szeged","country":"Hungary","distance":12.5}]}`
	got, err := ParseServers([]byte(good))
	if err != nil || len(got) != 1 || got[0].ID != 2265 || got[0].Distance == nil || *got[0].Distance != 12.5 {
		t.Fatalf("%+v %v", got, err)
	}
	many := `{"type":"serverList","servers":[`
	for i := 1; i <= MaxServers+1; i++ {
		if i > 1 {
			many += ","
		}
		many += `{"id":` + strconv.Itoa(i) + `,"name":"x"}`
	}
	many += `]}`
	for _, bad := range []string{
		`{"type":"result"}`, `{"type":"serverList","servers":[{"id":0,"name":"x"}]}`,
		`{"type":"serverList","servers":[{"id":2147483648,"name":"x"}]}`, `{"type":"serverList","servers":[{"id":1.5,"name":"x"}]}`,
		`{"type":"serverList","servers":[{"id":"1","name":"x"}]}`, `{"type":"serverList","servers":[{"id":1,"name":""}]}`,
		`{"type":"serverList","servers":[{"id":1,"name":"a\u0007"}]}`, `{"type":"serverList","servers":[{"id":1,"name":"` + strings.Repeat("a", 129) + `"}]}`,
		`{"type":"serverList","servers":[{"id":1,"name":"x"},{"id":1,"name":"y"}]}`,
		`{"type":"serverList","servers":[{"id":1,"name":"x","distance":-1}]}`, many, `not json`,
	} {
		if _, err := ParseServers([]byte(bad)); err == nil {
			t.Errorf("took %.80s", bad)
		}
	}
}

func FuzzParseServers(f *testing.F) {
	f.Add([]byte(`{"type":"serverList","servers":[{"id":1,"name":"x","location":"y","country":"z"}]}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		list, err := ParseServers(b)
		if err != nil {
			return
		}
		for _, s := range list {
			if s.ID < 1 || s.ID > maxServerID || len(s.Sponsor) > maxSponsor || s.Sponsor == "" {
				t.Fatalf("%+v", s)
			}
		}
	})
}
