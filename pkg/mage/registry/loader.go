package registry

import (
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/mrz1836/mage-x/pkg/utils"
)

// Loader handles dynamic loading of magefiles and command discovery
type Loader struct {
	registry *Registry
	verbose  bool
}

// NewLoader creates a new magefile loader
func NewLoader(registry *Registry) *Loader {
	if registry == nil {
		registry = Global()
	}
	return &Loader{
		registry: registry,
		verbose:  os.Getenv("MAGE_X_VERBOSE") == "true",
	}
}

const (
	// magefilesDirName is the directory mage builds instead of the project root.
	magefilesDirName = "magefiles"
	// rootMagefileName is the root magefile magex looks for. magex moves it
	// aside while mage runs when a magefiles/ directory exists too.
	rootMagefileName = "magefile.go"
	// mageBuildTag is the build tag mage selects magefiles with.
	mageBuildTag = "mage"
)

// MagefilePackageError reports magefiles mage can't build because they don't
// declare package main: mage compiles them together with a main file it
// generates, so every file it builds must be in package main, or the build
// fails with "found packages". Test files are not built, so they don't count.
type MagefilePackageError struct {
	// File is the path of the first file mage builds that isn't in package main.
	File string
	// Package is the package File declares.
	Package string
}

// Error describes the file, its package, and why mage can't build it.
func (e *MagefilePackageError) Error() string {
	return fmt.Sprintf("%s declares package %q, but mage builds magefiles only in package main", e.File, e.Package)
}

// checkMainPackage returns a *MagefilePackageError for the first of files,
// parsed with fset, that isn't in package main, or nil when all of them are.
func checkMainPackage(fset *token.FileSet, files []*ast.File) error {
	for _, file := range files {
		if name := file.Name.Name; name != "main" {
			return &MagefilePackageError{File: fset.Position(file.Package).Filename, Package: name}
		}
	}
	return nil
}

// mageSource says which Go files mage builds when magex delegates a command:
// rootFiles in the project root, or the files of magefilesDir. Both are empty
// when there is nothing for mage to build.
type mageSource struct {
	rootFiles    []string
	magefilesDir string
}

// DiscoverUserCommands discovers the targets mage would run for dir without
// compiling the magefiles.
//
// It selects Go files the way mage does (see findMageSource), so a target is
// listed exactly when mage can run it, then parses them together, since a
// namespace type may be declared in a different file from its methods.
//
// Returns the targets found, or nil when mage has no files to build in dir.
// An error means the files couldn't be listed, a root magefile couldn't be
// parsed, or the files aren't in package main, so mage can't run any target
// (a *MagefilePackageError, which errors.As finds); files in magefiles/ that
// can't be parsed are skipped.
func (l *Loader) DiscoverUserCommands(dir string) ([]CommandInfo, error) {
	src, err := findMageSource(dir)
	if err != nil {
		return nil, err
	}

	switch {
	case src.magefilesDir != "":
		commands, err := l.parseMagefilesDir(src.magefilesDir)
		if err != nil {
			return nil, fmt.Errorf("failed to parse magefiles directory: %w", err)
		}
		if l.verbose {
			utils.Info("%s", fmt.Sprintf("Discovered %d custom commands in magefiles/ directory", len(commands)))
		}
		return commands, nil
	case len(src.rootFiles) > 0:
		commands, err := l.parseMagefile(src.rootFiles...)
		if err != nil {
			return nil, fmt.Errorf("failed to parse magefile: %w", err)
		}
		if l.verbose {
			utils.Info("%s", fmt.Sprintf("Discovered %d custom commands in %d mage-tagged file(s)", len(commands), len(src.rootFiles)))
		}
		return commands, nil
	default:
		if l.verbose {
			utils.Info("No mage files found (magefile.go or magefiles/), using built-in commands only")
		}
		return nil, nil
	}
}

// findMageSource returns the Go files mage builds when magex delegates a
// command from dir.
//
// The rules mirror mage v1 (mage.Invoke and mage.Magefiles) together with how
// magex delegates (delegateToMage in cmd/magex):
//   - magex delegates only when dir has a magefile.go or a magefiles/
//     directory, so without either there is nothing to build
//   - in the project root, mage builds the files the mage build tag selects
//     that are excluded without it, that is files tagged //go:build mage
//   - when magefiles/ exists, magex moves magefile.go aside; mage still builds
//     the root if other mage-tagged files remain there, and otherwise builds
//     magefiles/ (if listing the root fails, mage uses magefiles/ too)
func findMageSource(dir string) (mageSource, error) {
	magefilesDir := filepath.Join(dir, magefilesDirName)
	info, err := os.Stat(magefilesDir)
	hasMagefilesDir := err == nil && info.IsDir()
	_, err = os.Stat(filepath.Join(dir, rootMagefileName))
	hasRootMagefile := err == nil
	if !hasMagefilesDir && !hasRootMagefile {
		return mageSource{}, nil
	}

	rootFiles, err := rootMageFiles(dir)
	if !hasMagefilesDir {
		if err != nil {
			return mageSource{}, fmt.Errorf("failed to parse magefile: %w", err)
		}
		return mageSource{rootFiles: rootFiles}, nil
	}

	rootFiles = slices.DeleteFunc(rootFiles, func(path string) bool {
		return filepath.Base(path) == rootMagefileName
	})
	if err == nil && len(rootFiles) > 0 {
		return mageSource{rootFiles: rootFiles}, nil
	}
	return mageSource{magefilesDir: magefilesDir}, nil
}

// rootMageFiles returns the files in dir that mage builds from a project root:
// those the mage build tag selects, minus those built without it.
func rootMageFiles(dir string) ([]string, error) {
	tagged, err := buildableGoFiles(mageBuildContext(mageBuildTag), dir)
	if err != nil {
		return nil, err
	}
	untagged, err := buildableGoFiles(mageBuildContext(), dir)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(tagged, func(path string) bool {
		return slices.Contains(untagged, path)
	}), nil
}

// mageBuildContext returns the build context mage lists magefiles with: the
// default context with the given build tags, for the platform magex runs on.
//
// mage selects magefiles for its own platform whatever GOOS and GOARCH say in
// the environment (internal.EnvWithGOOS; its -goos and -goarch flags apply only
// with -compile, which magex never passes), and magex runs mage on the same
// host. build.Default takes GOOS and GOARCH from the environment, so both are
// set back explicitly; otherwise a cross-compiling job would discover targets
// mage can't run, and miss ones it can.
func mageBuildContext(tags ...string) build.Context {
	ctx := build.Default
	ctx.GOOS, ctx.GOARCH = runtime.GOOS, runtime.GOARCH
	ctx.BuildTags = tags
	return ctx
}

// buildableGoFiles returns the paths of the Go files in dir that ctx builds
// into the package, as mage's listGoFiles does: test files, cgo files, and
// files the build constraints exclude are left out, a directory without Go
// files has none, and files of more than one package are tolerated.
func buildableGoFiles(ctx build.Context, dir string) ([]string, error) {
	pkg, err := ctx.ImportDir(dir, 0)
	if err != nil {
		var noGoErr *build.NoGoError
		if errors.As(err, &noGoErr) {
			return nil, nil
		}
		var multiplePkgErr *build.MultiplePackageError
		if !errors.As(err, &multiplePkgErr) {
			return nil, fmt.Errorf("failed to list Go files in %s: %w", dir, err)
		}
	}

	files := make([]string, 0, len(pkg.GoFiles))
	for _, name := range pkg.GoFiles {
		files = append(files, filepath.Join(dir, name))
	}
	return files, nil
}

// CommandInfo holds information about a discovered command
type CommandInfo struct {
	Name        string
	IsNamespace bool
	Namespace   string
	Method      string
	Description string
}

// parseMagefile parses root magefiles together to discover the targets mage
// can run. A root magefile that can't be parsed is an error, and so are
// magefiles outside package main (a *MagefilePackageError).
func (l *Loader) parseMagefile(paths ...string) ([]CommandInfo, error) {
	fset := token.NewFileSet()
	files := make([]*ast.File, 0, len(paths))
	for _, path := range paths {
		file, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			return nil, fmt.Errorf("failed to parse file %s: %w", path, err)
		}
		files = append(files, file)
	}
	if err := checkMainPackage(fset, files); err != nil {
		return nil, err
	}

	return mageTargets(files), nil
}

// parseMagefilesDir parses the Go files mage builds from a magefiles
// directory, those that match the build constraints with or without the mage
// tag, to discover the targets mage can run. Files that can't be parsed are
// skipped rather than failing the discovery; files outside package main are an
// error (a *MagefilePackageError), since mage can't build any of them then.
func (l *Loader) parseMagefilesDir(dir string) ([]CommandInfo, error) {
	paths, err := buildableGoFiles(mageBuildContext(mageBuildTag), dir)
	if err != nil {
		return nil, fmt.Errorf("failed to read magefiles directory: %w", err)
	}

	fset := token.NewFileSet()
	files := make([]*ast.File, 0, len(paths))
	for _, path := range paths {
		file, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			if l.verbose {
				utils.Info("Warning: failed to parse %s: %v", filepath.Base(path), err)
			}
			continue // Skip files that can't be parsed, don't fail the entire discovery
		}
		files = append(files, file)
	}
	if err := checkMainPackage(fset, files); err != nil {
		return nil, err
	}

	return mageTargets(files), nil
}

// mageTargets returns the targets mage would find in a magefile package: the
// exported functions with a target signature, and methods with one on types
// declared as mg.Namespace. Other exported functions, methods and types aren't
// targets, and mage refuses to run them.
func mageTargets(files []*ast.File) []CommandInfo {
	namespaces := make(map[string]bool)
	for _, file := range files {
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.TYPE {
				continue
			}
			for _, spec := range gen.Specs {
				if ts, ok := spec.(*ast.TypeSpec); ok && isMageNamespace(ts) {
					namespaces[ts.Name.Name] = true
				}
			}
		}
	}

	var commands []CommandInfo
	for _, file := range files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || !fn.Name.IsExported() || !isMageTarget(fn.Type) {
				continue
			}

			cmd := CommandInfo{
				Name:        fn.Name.Name,
				Description: extractDescription(fn.Doc),
			}
			if fn.Recv != nil {
				namespace := getReceiverType(fn.Recv)
				if !namespaces[namespace] {
					continue // mage only runs methods of mg.Namespace types
				}
				cmd.IsNamespace = true
				cmd.Namespace = namespace
				cmd.Method = fn.Name.Name
			}
			commands = append(commands, cmd)
		}
	}

	return commands
}

// isMageTarget reports whether a function signature is one mage runs as a
// target: an optional context.Context first, then only string, int, float64,
// bool or time.Duration arguments (plain or pointer), returning nothing or an
// error. This mirrors mage's own parse package.
func isMageTarget(ft *ast.FuncType) bool {
	params := ft.Params.List
	if len(params) > 0 && isSelector(params[0].Type, "context", "Context") {
		if len(params[0].Names) > 1 {
			return false // mage takes a single context
		}
		params = params[1:]
	}
	for _, param := range params {
		if !isMageArgType(param.Type) {
			return false
		}
	}

	switch ft.Results.NumFields() {
	case 0:
		return true
	case 1:
		ident, ok := ft.Results.List[0].Type.(*ast.Ident)
		return ok && ident.Name == "error"
	default:
		return false
	}
}

// isMageArgType reports whether mage accepts a target argument of this type
func isMageArgType(expr ast.Expr) bool {
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X // optional argument
	}
	if ident, ok := expr.(*ast.Ident); ok {
		switch ident.Name {
		case "string", "int", "float64", "bool":
			return true
		}
	}
	return isSelector(expr, "time", "Duration")
}

// isSelector reports whether expr is the qualified identifier pkg.name
func isSelector(expr ast.Expr, pkg, name string) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	ident, ok := sel.X.(*ast.Ident)
	return ok && ident.Name == pkg && sel.Sel.Name == name
}

// Helper functions

// isMageNamespace reports whether a type spec declares a mage namespace, which
// mage recognizes only as mg.Namespace spelled with the "mg" import name
func isMageNamespace(ts *ast.TypeSpec) bool {
	return isSelector(ts.Type, "mg", "Namespace")
}

// extractDescription extracts the description from doc comments
func extractDescription(doc *ast.CommentGroup) string {
	if doc == nil {
		return ""
	}

	var lines []string
	for _, comment := range doc.List {
		text := strings.TrimPrefix(comment.Text, "//")
		text = strings.TrimPrefix(text, "/*")
		text = strings.TrimSuffix(text, "*/")
		text = strings.TrimSpace(text)
		if text != "" {
			lines = append(lines, text)
		}
	}

	return strings.Join(lines, " ")
}

// getReceiverType extracts the receiver type name from a method
func getReceiverType(recv *ast.FieldList) string {
	if recv == nil || len(recv.List) == 0 {
		return ""
	}

	field := recv.List[0]
	if field.Type == nil {
		return ""
	}

	switch t := field.Type.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		if ident, ok := t.X.(*ast.Ident); ok {
			return ident.Name
		}
	}

	return ""
}
