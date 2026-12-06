package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/yottadynamics/yottacode/internal/hostgocache"
	"mvdan.cc/sh/v3/syntax"
)

// prepareHostGoCommand is a cache-placement policy, not a shell interpreter
// or an approval check. Only share for shapes whose effective directory we
// can determine. Other detected Go calls get a fresh, unshared layout. No
// PATH shim, shell function, or subprocess interception is needed.
func prepareHostGoCommand(ctx context.Context, command, cwd string) (string, bool, func(), error) {
	file, err := syntax.NewParser(syntax.Variant(syntax.LangPOSIX)).Parse(strings.NewReader(command), "")
	usesGo := false
	if err != nil {
		usesGo = runTestsCommandUsesGo(command)
	} else {
		syntax.Walk(file, func(node syntax.Node) bool {
			if call, ok := node.(*syntax.CallExpr); ok && detectsGoCall(call) {
				usesGo = true
			}
			return !usesGo
		})
	}
	if !usesGo {
		return command, false, nil, nil
	}
	var layout hostgocache.Layout
	var cleanup func()
	if dir, ok := shareableGoDir(file, cwd); err == nil && ok {
		layout, err = hostgocache.Resolve(ctx, dir)
	} else {
		layout, cleanup, err = hostgocache.NewUnshared()
	}
	if err != nil {
		return "", true, nil, err
	}
	if err := layout.Prepare(); err != nil {
		if cleanup != nil {
			cleanup()
		}
		return "", true, nil, err
	}
	var assignments []string
	for _, item := range layout.Environment() {
		key, value, _ := strings.Cut(item, "=")
		assignments = append(assignments, key+"="+shellQuoteSingle(value))
	}
	return "export " + strings.Join(assignments, " ") + " || exit $?\n" + command, true, cleanup, nil
}

func shareableGoDir(file *syntax.File, cwd string) (string, bool) {
	if file == nil || len(file.Stmts) != 1 {
		return "", false
	}
	stmt := file.Stmts[0]
	if stmt.Background || stmt.Negated || len(stmt.Redirs) > 0 {
		return "", false
	}
	if binary, ok := stmt.Cmd.(*syntax.BinaryCmd); ok {
		if binary.Op != syntax.AndStmt {
			return "", false
		}
		cd := simpleCall(binary.X)
		if cd == nil || len(cd.Assigns) != 0 || len(cd.Args) != 2 {
			return "", false
		}
		name, _ := literalShellWord(cd.Args[0])
		arg, literal := literalShellWord(cd.Args[1])
		if name != "cd" || !literal || arg == "" || strings.HasPrefix(arg, "-") ||
			(os.Getenv("CDPATH") != "" && !filepath.IsAbs(arg) && arg != "." && arg != ".." && !strings.HasPrefix(arg, "./") && !strings.HasPrefix(arg, "../")) {
			return "", false
		}
		// cd uses logical paths by default; -C below uses OS chdir. For
		// '..' and symlinks, share only when both interpretations agree.
		next, ok := existingGoDir(cwd, arg)
		if !ok {
			return "", false
		}
		logical := arg
		if !filepath.IsAbs(logical) {
			logical = filepath.Join(cwd, logical)
		}
		logical, err := filepath.EvalSymlinks(logical)
		if err != nil || next != logical {
			return "", false
		}
		if pwd := os.Getenv("PWD"); filepath.IsAbs(pwd) && pwd != cwd {
			// Some shells keep an inherited logical PWD when it names cwd.
			if current, e1 := os.Stat(cwd); e1 == nil {
				if inherited, e2 := os.Stat(pwd); e2 == nil && os.SameFile(current, inherited) && !filepath.IsAbs(arg) {
					alternative, err := filepath.EvalSymlinks(filepath.Join(pwd, arg))
					if err != nil || alternative != next {
						return "", false
					}
				}
			}
		}
		cwd, stmt = next, binary.Y
	}
	call := simpleCall(stmt)
	if call == nil || goArgs(call) == nil {
		return "", false
	}
	// Reject dynamic arguments: a shell expansion can introduce -C where
	// Go accepts it. Keep the complete command unchanged at execution time.
	var args []string
	for _, word := range goArgs(call) {
		arg, ok := literalShellWord(word)
		if !ok {
			return "", false
		}
		args = append(args, arg)
	}
	var target string
	seen := false
	for i := 0; i < len(args); i++ {
		flag, value, inline := strings.Cut(args[i], "=")
		if flag != "-C" && flag != "--C" {
			continue
		}
		// Go accepts -C before the subcommand and immediately after a
		// command name (including go mod download / go work sync).
		if seen || !isGoChdirPosition(args, i) {
			return "", false
		}
		seen = true
		if !inline {
			i++
			if i == len(args) {
				return "", false
			}
			value = args[i]
		}
		target = value
	}
	if seen {
		return existingGoDir(cwd, target)
	}
	return cwd, true
}

func isGoChdirPosition(args []string, i int) bool {
	if i == 0 {
		return true
	}
	if i == 1 {
		switch args[0] {
		case "bug", "build", "clean", "doc", "env", "fix", "fmt", "generate", "get", "install", "list", "run", "test", "tool", "version", "vet", "mod", "work", "telemetry":
			return true
		}
	}
	if i == 2 {
		switch args[0] + " " + args[1] {
		case "mod download", "mod edit", "mod graph", "mod init", "mod tidy", "mod vendor", "mod verify", "mod why", "work edit", "work init", "work sync", "work use", "work vendor":
			return true
		}
	}
	return false
}

func simpleCall(stmt *syntax.Stmt) *syntax.CallExpr {
	if stmt.Background || stmt.Negated || len(stmt.Redirs) != 0 {
		return nil
	}
	call, _ := stmt.Cmd.(*syntax.CallExpr)
	return call
}

func detectsGoCall(call *syntax.CallExpr) bool {
	if goArgs(call) != nil {
		return true
	}
	if len(call.Args) < 2 {
		return false
	}
	name, _ := literalShellWord(call.Args[0])
	if name != "exec" && filepath.Base(name) != "env" {
		return false
	}
	for _, word := range call.Args[1:] {
		arg, ok := literalShellWord(word)
		if ok && (strings.HasPrefix(arg, "-") || strings.Contains(arg, "=")) {
			continue
		}
		return ok && filepath.Base(arg) == "go"
	}
	return false
}

func goArgs(call *syntax.CallExpr) []*syntax.Word {
	args := call.Args
	for len(args) > 0 {
		name, _ := literalShellWord(args[0])
		switch {
		case name == "command" && len(args) > 1:
			args = args[1:]
			if name, _ := literalShellWord(args[0]); name == "--" {
				args = args[1:]
			}
		case filepath.Base(name) == "go":
			return args[1:]
		default:
			return nil
		}
	}
	return nil
}

func literalShellWord(word *syntax.Word) (string, bool) {
	var result strings.Builder
	for _, part := range word.Parts {
		switch p := part.(type) {
		case *syntax.Lit:
			if strings.ContainsAny(p.Value, "\\*?[~") {
				return "", false
			}
			result.WriteString(p.Value)
		case *syntax.SglQuoted:
			result.WriteString(p.Value)
		case *syntax.DblQuoted:
			for _, quoted := range p.Parts {
				lit, ok := quoted.(*syntax.Lit)
				if !ok || strings.Contains(lit.Value, "\\") {
					return "", false
				}
				result.WriteString(lit.Value)
			}
		default:
			return "", false
		}
	}
	return result.String(), true
}

func existingGoDir(cwd, dir string) (string, bool) {
	if dir == "" {
		return "", false
	}
	if !filepath.IsAbs(dir) {
		// Join would erase '..' before the OS can resolve symlinks.
		dir = cwd + string(filepath.Separator) + dir
	}
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", false
	}
	info, err := os.Stat(canonical)
	return canonical, err == nil && info.IsDir()
}
