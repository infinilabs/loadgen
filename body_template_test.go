// Copyright (C) INFINI Labs & INFINI LIMITED.
//
// The INFINI Loadgen is offered under the GNU Affero General Public License v3.0
// and as commercial software.
//
// For commercial licensing, contact us at:
//   - Website: infinilabs.com
//   - Email: hello@infini.ltd
//
// Open Source licensed under AGPL V3:
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program. If not, see <http://www.gnu.org/licenses/>.

package main

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"strings"
	"testing"

	"infini.sh/framework/core/util"
	"infini.sh/framework/lib/fasthttp"
)

func initBodyWorkload(tb testing.TB, r *Request, vars []Variable) *LoaderConfig {
	tb.Helper()
	oldDict, oldVariables := dict, variables
	dict = map[string][]string{}
	tb.Cleanup(func() { dict, variables = oldDict, oldVariables })
	r.Method, r.Url = "POST", "http://example.test/_bulk"
	cfg := &LoaderConfig{Variable: vars, Requests: []RequestItem{{Request: r}}}
	if err := cfg.Init(); err != nil {
		tb.Fatal(err)
	}
	return cfg
}

func TestBodyVariablePrecedence(t *testing.T) {
	r := &Request{Body: "$[[city]]/$[[label]]/$[[meta.kind]]/$[[unregistered]]\n", RepeatBodyNTimes: 2}
	cfg := initBodyWorkload(t, r, []Variable{
		{Name: "city", Type: "file", Data: []string{"Paris"}},
		{Name: "label", Type: "list", Data: []string{"tag-0"}, Replace: map[string]string{"0": "1"}},
		{Name: "meta.kind", Type: "list", Data: []string{"global"}},
	})
	var req fasthttp.Request
	check := func(ctx util.MapStr, expected string) {
		t.Helper()
		cfg.Requests[0].prepareRequest(cfg, ctx, &req)
		if got := string(req.Body()); got != strings.Repeat(expected+"\n", 2) {
			t.Fatalf("body %q, want two lines of %q", got, expected)
		}
	}
	check(nil, "Paris/tag-1/global/not_found")
	check(util.MapStr{"city": "Oslo", "meta": util.MapStr{"kind": "local"}}, "Oslo/tag-1/local/not_found")
	r.RuntimeVariables = map[string]string{"city": "label"}
	check(nil, "tag-1/tag-1/global/not_found")
	r.RuntimeBodyLineVariables = map[string]string{"label": "meta.kind"}
	check(nil, "tag-1/global/global/not_found")
}

func TestRepeatedBodySamplesEveryOccurrence(t *testing.T) {
	r := &Request{Body: "$[[v]] $[[v]] $[[id]]\n", RepeatBodyNTimes: 128}
	cfg := initBodyWorkload(t, r, []Variable{
		{Name: "v", Type: "list", Data: []string{"A", "B"}},
		{Name: "id", Type: "uuid"},
	})
	var req fasthttp.Request
	cfg.Requests[0].prepareRequest(cfg, nil, &req)
	lines := strings.Split(strings.TrimSuffix(string(req.Body()), "\n"), "\n")
	seen := make(map[string]bool)
	pairs := make(map[string]bool)
	if len(lines) != 128 {
		t.Fatalf("got %d lines", len(lines))
	}
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) != 3 || seen[fields[2]] || fields[2] == "not_found" {
			t.Fatalf("invalid or repeated row %q", line)
		}
		seen[fields[2]] = true
		pairs[fields[0]+fields[1]] = true
	}
	if len(pairs) != 4 {
		t.Fatalf("expected independent list draws, got %v", pairs)
	}
}

func TestWorkerResetsBodyBetweenRequests(t *testing.T) {
	original := compress
	defer func() { compress = original }()
	r := &Request{Body: "$[[msg]]", RepeatBodyNTimes: 3}
	cfg := initBodyWorkload(t, r, nil)
	req := defaultHTTPPool.AcquireRequest()
	defer defaultHTTPPool.ReleaseRequest(req)
	for _, compressed := range []bool{false, true, false} {
		compress = compressed
		for _, msg := range []string{strings.Repeat("hello", 8192), "x", ""} {
			cfg.Requests[0].prepareRequest(cfg, util.MapStr{"msg": msg}, req)
			body := req.Body()
			if compressed {
				reader, err := gzip.NewReader(bytes.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				body, err = io.ReadAll(reader)
				if err != nil {
					t.Fatal(err)
				}
				if err := reader.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if got, want := string(body), strings.Repeat(msg, 3); got != want {
				t.Fatalf("gzip=%v got %d bytes, want %d", compressed, len(got), len(want))
			}
		}
	}
	r.SimpleMode = true
	cfg.Requests[0].prepareRequest(cfg, nil, req)
	if len(req.Body()) != 0 {
		t.Fatal("empty request retained previous body")
	}
}

func BenchmarkDictionaryBody(b *testing.B) {
	var fields []string
	var vars []Variable
	for i := 0; i < 200; i++ {
		name := fmt.Sprintf("field_%04d", i)
		fields = append(fields, fmt.Sprintf(`"%s":"$[[%s]]"`, name, name))
		vars = append(vars, Variable{Name: name, Type: "list", Data: []string{"short", "a much longer string", "another value"}})
	}
	r := &Request{Body: strings.Repeat("{"+strings.Join(fields, ",")+"}\n", 25), RepeatBodyNTimes: 40}
	cfg := initBodyWorkload(b, r, vars)
	req := defaultHTTPPool.AcquireRequest()
	defer defaultHTTPPool.ReleaseRequest(req)
	cfg.Requests[0].prepareRequest(cfg, nil, req)
	b.SetBytes(int64(len(req.Body())))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cfg.Requests[0].prepareRequest(cfg, nil, req)
	}
}
