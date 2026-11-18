package main

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"
)

// fsPackages are the packages whose functions and flags open, create or change files.
func fsPackages() []string { return []string{"os", "syscall", "golang.org/x/sys/unix", "io/ioutil"} }

// writeNames are the functions and open flags of fsPackages that write: a read-only opener's
// file that names nmb.conf holds none of them (F-04a 6.3 T-30: no package other than C-01
// opens the file for writing).
func writeNames() []string {
	return []string{"O_WRONLY", "O_RDWR", "O_CREATE", "O_CREAT", "O_APPEND", "O_TRUNC", "Create", "CreateTemp",
		"WriteFile", "Rename", "Renameat", "Renameat2", "Remove", "RemoveAll", "Unlink", "Unlinkat", "Truncate",
		"Ftruncate", "Link", "Linkat", "Symlink", "Symlinkat", "Chmod", "Fchmod", "Fchmodat", "Chown", "Fchown",
		"Lchown", "Fchownat", "Mkdir", "MkdirAll", "Creat", "TempFile"}
}

// writeMethods are the methods (of *os.Root, *os.File and the like) that write.
func writeMethods() []string {
	return []string{"Create", "WriteFile", "Rename", "Remove", "RemoveAll", "Truncate", "Chmod", "Chown", "Lchown",
		"Link", "Symlink", "Mkdir", "MkdirAll"}
}

// writeMarker returns the first write of a file: a write function or flag of fsPackages
// (through any import name) or a call of a write method on any value.
func writeMarker(f *ast.File, info *types.Info) (token.Pos, string, bool) {
	var pos token.Pos
	var name string
	ast.Inspect(f, func(n ast.Node) bool {
		if name != "" {
			return false
		}
		if sel, ok := n.(*ast.SelectorExpr); ok && fsWrite(sel, info) {
			pos, name = sel.Pos(), sel.Sel.Name
		}
		if call, ok := n.(*ast.CallExpr); ok && methodWrite(call, info) {
			pos, name = call.Pos(), call.Fun.(*ast.SelectorExpr).Sel.Name
		}
		return true
	})
	return pos, name, name != ""
}

func pkgOf(sel *ast.SelectorExpr, info *types.Info) (string, bool) {
	id, ok := sel.X.(*ast.Ident)
	if !ok {
		return "", false
	}
	pn, ok := info.Uses[id].(*types.PkgName)
	if !ok {
		return "", false
	}
	return pn.Imported().Path(), true
}

func fsWrite(sel *ast.SelectorExpr, info *types.Info) bool {
	p, ok := pkgOf(sel, info)
	return ok && slices.Contains(fsPackages(), p) && slices.Contains(writeNames(), sel.Sel.Name)
}

func methodWrite(call *ast.CallExpr, info *types.Info) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	if _, isPkg := pkgOf(sel, info); isPkg {
		return false
	}
	return slices.Contains(writeMethods(), sel.Sel.Name)
}
