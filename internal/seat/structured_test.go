package seat

import (
	"encoding/json"
	"testing"
)

func TestDecodeAllPromisedFields(t *testing.T) {
	type body struct {
		OK    bool  `json:"ok"`
		Items []int `json:"items"`
	}
	if !json.Valid(Schema[body]()) {
		t.Fatal("invalid schema")
	}
	if b, e := DecodeAnswer[body]([]byte(`{"items":[1],"ok":false}`)); e != nil || b.OK || len(b.Items) != 1 {
		t.Fatal(b, e)
	}
	for _, s := range []string{`{"items":[]}`, `{"items":[null],"ok":false}`, `{"items":null,"ok":true}`, `{"Items":[],"ok":true}`, `{"items":[],"ok":true,"x":1}`, `{"items":[],"ok":true,"OK":false}`} {
		if _, e := DecodeAnswer[body]([]byte(s)); e == nil {
			t.Error(s)
		}
	}
}
