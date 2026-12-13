package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"testing"
)

type contractCase struct {
	Name, Mode, Error string
	Limits            MockLimits
	Requests          []*struct {
		Tool string
		Args any
	}
	Results []map[string]any
	Started []int
	Marks   []string
}

type contractEval func(context.Context, string, string) (any, error)

func testSharedContract(t *testing.T, newGroup func(*testing.T, *MockSession) contractEval, source func(contractCase) string, languageSource func(string, map[string]string) string) {
	t.Helper()
	var fixture struct {
		Cases         []contractCase
		LanguageCases []struct {
			Name, Error string
			Request     struct {
				Tool        string
				ValueSource map[string]string
			}
			Started []int
			Marks   []string
		}
	}
	data, err := os.ReadFile("testdata/contract.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	for _, tc := range fixture.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			host := mockHost(t, tc.Limits)
			got, err := newGroup(t, host)(t.Context(), "fixture", source(tc))
			if tc.Error != "" {
				assertContractProtocolError(t, got, err, tc.Error)
			} else {
				if err != nil {
					t.Fatal(err)
				}
				results, ok := got.([]any)
				if !ok || results == nil || len(results) != len(tc.Results) {
					t.Fatalf("results = %#v; want %#v", got, tc.Results)
				}
				for i, want := range tc.Results {
					if wantErr, ok := want["error"].(map[string]any); ok && wantErr["message"] == nil {
						if result, ok := results[i].(map[string]any); ok {
							if gotErr, ok := result["error"].(map[string]any); ok {
								delete(gotErr, "message")
							}
						}
					}
					if !reflect.DeepEqual(results[i], want) {
						t.Fatalf("result %d = %#v; want %#v", i, results[i], want)
					}
				}
			}
			assertContractTrace(t, host, tc.Started, tc.Marks)
			assertContractSubmissions(t, host, tc)
		})
	}
	for _, tc := range fixture.LanguageCases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			host := mockHost(t, MockLimits{})
			src := languageSource(tc.Request.Tool, tc.Request.ValueSource)
			got, err := newGroup(t, host)(t.Context(), "fixture", src)
			assertContractProtocolError(t, got, err, tc.Error)
			assertContractTrace(t, host, tc.Started, tc.Marks)
		})
	}
}

func assertContractProtocolError(t *testing.T, got any, err error, code string) {
	t.Helper()
	var protocol *ProtocolError
	if got != nil || !errors.As(err, &protocol) || protocol.Code != code {
		t.Fatalf("result = %#v, error = %v; want %s", got, err, code)
	}
}

func assertContractTrace(t *testing.T, host *MockSession, started []int, marks []string) {
	t.Helper()
	var positions []int
	trace := host.Trace()
	for _, event := range trace {
		if event.Kind == "start" {
			positions = append(positions, event.Index)
		}
	}
	slices.Sort(positions)
	if !slices.Equal(positions, started) || !slices.Equal(host.Marks(), marks) || (len(started) == 0 && len(trace) != 0) {
		t.Fatalf("trace = %+v, marks = %v; want starts %v and marks %v", trace, host.Marks(), started, marks)
	}
}

func assertContractSubmissions(t *testing.T, host *MockSession, tc contractCase) {
	t.Helper()
	var submitted []TraceEvent
	for _, event := range host.Trace() {
		if event.Kind == "submit" {
			submitted = append(submitted, event)
		}
	}
	if tc.Error != "" || tc.Mode == "task" {
		if len(submitted) != 0 {
			t.Fatalf("unexpected submissions: %+v", submitted)
		}
		return
	}
	if len(submitted) != len(tc.Requests) {
		t.Fatalf("submissions = %+v; want %d", submitted, len(tc.Requests))
	}
	for i, event := range submitted {
		req := tc.Requests[i]
		if event.Cell != "fixture" || event.Index != i || event.Tool != req.Tool || !reflect.DeepEqual(event.Args, req.Args) {
			t.Fatalf("submission %d = %+v; want %+v", i, event, req)
		}
	}
}
