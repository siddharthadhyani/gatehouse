package config

import "testing"

// FuzzParse asserts a property rather than an outcome: whatever bytes arrive,
// Parse must either return an error or a configuration that validates. It must
// never panic, and it must never return a config that would have been rejected.
//
// Configuration is operator input today, but a future admin API that accepts a
// document makes this a remote attack surface, so the invariant is worth
// pinning now.
func FuzzParse(f *testing.F) {
	seeds := []string{
		`{}`,
		`{"backends":[{"name":"a","url":"http://127.0.0.1:9001"}]}`,
		`{"listen":":8080","backends":[]}`,
		`{"backends":[{"name":"a","url":"ftp://x"}]}`,
		`{"routing":{"max_retries":-1}}`,
		`{"rate_limit":{"enabled":true,"key":"header:"}}`,
		`{"server":{"trusted_proxies":["::/0","not-a-cidr"]}}`,
		`{"backends":[{"name":"a","url":"http://h/a?b=c"}]}`,
		`null`,
		`[]`,
		`{"unknown":1}`,
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		cfg, err := Parse(data)
		if err != nil {
			return
		}
		if verr := cfg.Validate(); verr != nil {
			t.Fatalf("Parse returned a config that fails Validate: %v", verr)
		}
		// A returned config must always be usable: at least one backend with a
		// resolvable URL, so the proxy cannot start with an empty fleet.
		if len(cfg.Backends) == 0 {
			t.Fatal("Parse accepted a config with no backends")
		}
	})
}
