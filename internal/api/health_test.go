package api

import (
	"errors"
	"testing"
)

func TestHealth(t *testing.T) {
	offline := errors.New("offline")
	tests := []struct {
		path string
		err  error
		want int
	}{
		{"/livez", offline, 200},
		{"/readyz", nil, 200},
		{"/readyz", offline, 503},
	}
	for _, test := range tests {
		for _, method := range []string{"GET", "HEAD"} {
			res := request(testHandler(&policyStub{err: test.err}), method, test.path, "", "")
			if res.Code != test.want {
				t.Errorf("%s %s with store error %v = %d, want %d", method, test.path, test.err, res.Code, test.want)
			}
		}
	}
}
