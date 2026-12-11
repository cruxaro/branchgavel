package main

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIWorkflows(t *testing.T) {
	dir := filepath.Join("..", "..", "examples")
	catalog := filepath.Join(dir, "catalog.json")
	baseline := filepath.Join(dir, "baseline.json")
	request := filepath.Join(dir, "request.json")
	conflict := filepath.Join(dir, "conflict.json")
	ctx := context.Background()
	var output, diagnostic bytes.Buffer
	invoke := func(args ...string) int {
		t.Helper()
		output.Reset()
		diagnostic.Reset()
		status, err := run(ctx, args, strings.NewReader(""), &output, &diagnostic)
		if err != nil {
			t.Fatalf("%v: %v (%s)", args, err, diagnostic.String())
		}
		return status
	}
	if invoke("resolve", "-work", "1", catalog, request) != 2 || !strings.Contains(output.String(), "work_budget") {
		t.Fatal("expected an indeterminate result")
	}
	if invoke("resolve", catalog, conflict) != 1 || !strings.Contains(output.String(), "unsatisfiable") {
		t.Fatal("expected a checked conflict")
	}
	result := output.String()
	output.Reset()
	status, err := run(ctx, []string{"explain", catalog, conflict, "-"}, strings.NewReader(result), &output, &diagnostic)
	if err != nil || status != 0 || !strings.Contains(output.String(), "requires codec ^3.0.0") {
		t.Fatalf("conflict explanation %d %v %s", status, err, output.String())
	}
	if invoke("resolve", "-lock-only", baseline, request) != 0 {
		t.Fatal("expected baseline lock")
	}
	lock := output.String()
	output.Reset()
	status, err = run(ctx, []string{"upgrade", "-allow-changes", baseline, catalog, request, "-", "studio"},
		strings.NewReader(lock), &output, &diagnostic)
	if err != nil || status != 0 || !strings.Contains(output.String(), "2.1.0") {
		t.Fatalf("upgrade plan %d %v %s", status, err, output.String())
	}
}

func TestNamedInputMustBeARegularFile(t *testing.T) {
	_, err := load(t.TempDir(), strings.NewReader(""), func(r io.Reader) (string, error) {
		t.Error("attempted to decode nonregular file")
		return "", nil
	})
	if err == nil {
		t.Fatal("accepted directory as input")
	}
}
