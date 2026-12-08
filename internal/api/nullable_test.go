package api

import (
	"encoding/json"
	"testing"
)

func TestNullable(t *testing.T) {
	var in providerInput
	cases := []struct {
		body    string
		set     bool
		value   *string
		wantErr bool
	}{
		{`{}`, false, nil, false},
		{`{"secret":null}`, true, nil, false},
		{`{"secret":""}`, true, ptr(""), false},
		{`{"secret":"s3"}`, true, ptr("s3"), false},
		{`{"secret":5}`, false, nil, true},
	}
	for _, c := range cases {
		in = providerInput{}
		err := json.Unmarshal([]byte(c.body), &in)
		if (err != nil) != c.wantErr {
			t.Fatalf("%s: err = %v", c.body, err)
		}
		if c.wantErr {
			continue
		}
		if in.Secret.Set != c.set || (in.Secret.V == nil) != (c.value == nil) || (c.value != nil && *in.Secret.V != *c.value) {
			t.Fatalf("%s: got %+v", c.body, in.Secret)
		}
	}
}
