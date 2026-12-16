package arch

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// sources parses every Go file in the module, tests included.
func sources(t *testing.T) (*token.FileSet, map[string]*ast.File) {
	t.Helper()
	fset := token.NewFileSet()
	pathToFile := map[string]*ast.File{}
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && path != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" || d.Name() == "web") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			return err
		}
		pathToFile[path] = f
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(pathToFile) < 20 {
		t.Fatalf("found only %d Go files; the walk is broken", len(pathToFile))
	}
	return fset, pathToFile
}

// docGroups are the comments that document a declaration, which may run longer.
func docGroups(f *ast.File) map[*ast.CommentGroup]bool {
	docs := map[*ast.CommentGroup]bool{f.Doc: true}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncDecl:
			docs[n.Doc] = true
		case *ast.GenDecl:
			docs[n.Doc] = true
		case *ast.TypeSpec:
			docs[n.Doc] = true
		case *ast.ValueSpec:
			docs[n.Doc] = true
		case *ast.Field:
			docs[n.Doc] = true
		}
		return true
	})
	return docs
}

// Comments explain why in one line. Longer prose goes stale and invites shortcuts;
// move the knowledge into a name, a type, a test or docs/design.md.
func TestCommentsAreOneLine(t *testing.T) {
	fset, files := sources(t)
	for _, f := range files {
		docs := docGroups(f)
		for _, g := range f.Comments {
			if docs[g] || len(g.List) == 1 || strings.HasPrefix(g.List[0].Text, "//go:") {
				continue
			}
			t.Errorf("%s: %d-line comment; keep the one-line why and move the rest into code or docs/design.md",
				fset.Position(g.Pos()), len(g.List))
		}
	}
}

// Commented-out code is dead weight that agents copy back in.
func TestNoCommentedOutCode(t *testing.T) {
	fset, files := sources(t)
	for _, f := range files {
		for _, g := range f.Comments {
			for _, c := range g.List {
				text := strings.TrimSpace(strings.TrimPrefix(c.Text, "//"))
				if strings.HasSuffix(text, "{") || strings.HasSuffix(text, ");") || strings.HasPrefix(text, "if err != nil") {
					t.Errorf("%s: looks like commented-out code; delete it, git remembers", fset.Position(c.Pos()))
				}
			}
		}
	}
}
