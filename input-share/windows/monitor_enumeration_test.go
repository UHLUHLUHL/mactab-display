package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// A callback allocated by a periodic display query cannot be freed on Windows.
// Guard the OS-specific paths even when tests run on the Mac build host.
func TestPeriodicMonitorQueriesReuseNativeCallbacks(t *testing.T) {
	for _, file := range []string{"winapi_windows.go", "displayconfig_windows.go", "monitor_enumeration_windows.go"} {
		tree, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range tree.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || (fn.Name.Name != "GetMonitors" && fn.Name.Name != "physicalFor" && fn.Name.Name != "enumerateMonitors") {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				selector, ok := call.Fun.(*ast.SelectorExpr)
				if ok && (selector.Sel.Name == "NewCallback" || selector.Sel.Name == "NewCallbackCDecl") {
					t.Errorf("%s allocates a native callback on every call", fn.Name.Name)
				}
				return true
			})
		}
	}
}
