package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestToolValidate(t *testing.T) {
	validHandler := func(_ context.Context, _ *Call) (any, error) { return nil, nil }
	valid := Tool{
		Name:        "directory.members.get",
		Description: "get a member",
		Scopes:      []string{"directory.members:read"},
		Handler:     validHandler,
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid tool rejected: %v", err)
	}
	cases := []struct {
		name string
		tool Tool
		want string
	}{
		{"empty name", Tool{Scopes: []string{"s"}, Handler: validHandler}, "name is required"},
		{"no handler", Tool{Name: "a.b", Scopes: []string{"s"}}, "handler is required"},
		{"no scopes", Tool{Name: "a.b", Handler: validHandler}, "at least one required scope"},
		{"empty scope", Tool{Name: "a.b", Scopes: []string{" "}, Handler: validHandler}, "empty required scope"},
		{"bad schema", Tool{Name: "a.b", Scopes: []string{"s"}, Handler: validHandler, InputSchema: json.RawMessage("{")}, "not valid JSON"},
		{"space in name", Tool{Name: "a b", Scopes: []string{"s"}, Handler: validHandler}, "invalid tool name"},
	}
	for _, tc := range cases {
		err := tc.tool.Validate()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got err %v, want contains %q", tc.name, err, tc.want)
		}
	}
}

func TestRegistryRegisterAndOrder(t *testing.T) {
	reg := NewRegistry()
	mk := func(name string) Tool {
		return Tool{Name: name, Description: "d", Scopes: []string{"scope:" + name}, Handler: func(_ context.Context, _ *Call) (any, error) { return nil, nil }}
	}
	if err := reg.RegisterAll(mk("b.tool"), mk("a.tool")); err != nil {
		t.Fatalf("register: %v", err)
	}
	tools := reg.Tools()
	if len(tools) != 2 || tools[0].Name != "b.tool" || tools[1].Name != "a.tool" {
		t.Fatalf("Tools() should preserve registration order, got %+v", tools)
	}
	if _, ok := reg.Lookup("a.tool"); !ok {
		t.Fatal("Lookup(a.tool) not found")
	}
	if _, ok := reg.Lookup("nope"); ok {
		t.Fatal("Lookup(nope) should be false")
	}
	if reg.Len() != 2 {
		t.Fatalf("Len()=%d, want 2", reg.Len())
	}
	if err := reg.Register(mk("a.tool")); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("duplicate register err=%v, want duplicate error", err)
	}
	// Tools() 返回副本：改它不影响 registry。
	tools[0].Name = "mutated"
	if got, _ := reg.Lookup("b.tool"); got.Name != "b.tool" {
		t.Fatal("Tools() must return a copy")
	}
}

func TestResourceValidate(t *testing.T) {
	h := func(_ context.Context, _ *Call) (any, error) { return nil, nil }
	if err := (Resource{Name: "tenant-directory", Tools: []Tool{{Name: "a.b", Scopes: []string{"s"}, Handler: h}}}).Validate(); err != nil {
		t.Fatalf("valid resource rejected: %v", err)
	}
	if err := (Resource{Name: ""}).Validate(); err == nil {
		t.Fatal("empty resource name should fail")
	}
	if err := (Resource{Name: "a/b"}).Validate(); err == nil {
		t.Fatal("resource name with slash should fail")
	}
	dup := Resource{Name: "r", Tools: []Tool{
		{Name: "same", Scopes: []string{"s"}, Handler: h},
		{Name: "same", Scopes: []string{"s"}, Handler: h},
	}}
	if err := dup.Validate(); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("duplicate tool should fail, got %v", err)
	}
}

func TestCallDecodeArguments(t *testing.T) {
	var out map[string]any
	if err := (&Call{}).DecodeArguments(&out); err != nil {
		t.Fatalf("nil args: %v", err)
	}
	if err := (&Call{Arguments: json.RawMessage(`{"userID":"u1"}`)}).DecodeArguments(&out); err != nil {
		t.Fatalf("decode args: %v", err)
	}
	if out["userID"] != "u1" {
		t.Fatalf("decoded userID=%v, want u1", out["userID"])
	}
}
