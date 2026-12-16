package probe

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// OpenClawOwnStart is how a user's own openclaw-gateway.service starts
// OpenClaw once AI-Intune's drop-in is left out: the command the unit file
// and the user's other drop-ins give, and the OpenClaw it runs.
type OpenClawOwnStart struct {
	// ExecStart is the command, its words joined by single spaces after %h
	// is expanded.
	ExecStart  string
	NodePath   string
	IndexJS    string
	RunningDir string
	// Args are the gateway arguments after index.js.
	Args []string
	// Version is the version in the running directory's package.json.
	Version string
}

// ReadOpenClawOwnStart reads the unit file and the drop-ins systemd lists
// for openclaw-gateway.service, in systemd's order, leaving out AI-Intune's
// release drop-in under home, and says how the unit would start OpenClaw
// without it.
//
// It reads only what it can read for certain. A command with quoting,
// escapes, variables or specifiers other than %h and %%, more than one
// command, a Node or an OpenClaw that is not there, or one inside
// AI-Intune's own folder is an error that says why; handing OpenClaw back to
// such a unit is left to the person.
func ReadOpenClawOwnStart(home, fragment string, dropIns []string) (OpenClawOwnStart, error) {
	return readOpenClawOwnStart(installDeps{home: home}, fragment, dropIns)
}

func readOpenClawOwnStart(deps installDeps, fragment string, dropIns []string) (OpenClawOwnStart, error) {
	var own OpenClawOwnStart
	ours := filepath.Join(deps.home, ".config", "systemd", "user", "openclaw-gateway.service.d", model.OpenClawReleaseDropIn)
	var commands []string
	for _, path := range append([]string{fragment}, dropIns...) {
		if path == "" || filepath.Clean(path) == ours {
			continue
		}
		body, err := readUnitFile(deps.fsPath(path))
		if err != nil {
			return own, fmt.Errorf("cannot read %s: %v", path, err)
		}
		for _, v := range unitExecStarts(body) {
			if v == "" {
				// "ExecStart=" with no value drops every command before it.
				commands = nil
				continue
			}
			commands = append(commands, v)
		}
	}
	switch len(commands) {
	case 0:
		return own, errors.New("the unit has no ExecStart of its own")
	case 1:
	default:
		return own, fmt.Errorf("the unit has %d ExecStart commands of its own, and AI-Intune reads only one", len(commands))
	}
	argv, err := splitUnitCommand(commands[0], deps.home)
	if err != nil {
		return own, fmt.Errorf("cannot read its ExecStart %q: %v", commands[0], err)
	}
	own.ExecStart = strings.Join(argv, " ")
	own.NodePath = argv[0]
	for i, arg := range argv[1:] {
		if strings.HasSuffix(arg, "/dist/index.js") {
			own.IndexJS = arg
			own.RunningDir = strings.TrimSuffix(arg, "/dist/index.js")
			own.Args = append([]string(nil), argv[i+2:]...)
			break
		}
	}
	if !filepath.IsAbs(own.NodePath) {
		return own, fmt.Errorf("its ExecStart starts with %q, which is not an absolute path", own.NodePath)
	}
	if own.IndexJS == "" || !filepath.IsAbs(own.IndexJS) {
		return own, fmt.Errorf("its ExecStart %q does not run an OpenClaw .../dist/index.js", own.ExecStart)
	}

	clawctl := filepath.Join(deps.home, ".local", "share", "clawctl")
	if insideFolder(deps, own.NodePath, clawctl) {
		return own, fmt.Errorf("its ExecStart runs AI-Intune's Node runtime (%s), not a Node of your own", own.NodePath)
	}
	if insideFolder(deps, own.IndexJS, clawctl) {
		return own, fmt.Errorf("its ExecStart runs AI-Intune's own copy of OpenClaw (%s), not one of your own", own.IndexJS)
	}
	if info, err := os.Stat(deps.fsPath(own.NodePath)); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return own, fmt.Errorf("the Node its ExecStart names, %s, is not there", own.NodePath)
	}
	if info, err := os.Stat(deps.fsPath(own.IndexJS)); err != nil || !info.Mode().IsRegular() {
		return own, fmt.Errorf("the OpenClaw its ExecStart names, %s, is not there", own.IndexJS)
	}
	version, err := readPackageVersion(deps.fsPath(filepath.Join(own.RunningDir, "package.json")))
	if err != nil {
		return own, fmt.Errorf("cannot read the version of %s: %v", own.RunningDir, err)
	}
	own.Version = version
	return own, nil
}

// insideFolder says whether path is inside folder, either as written or
// after its links are followed.
func insideFolder(deps installDeps, path, folder string) bool {
	if underFolder(filepath.Clean(path), folder) {
		return true
	}
	real, err := filepath.EvalSymlinks(deps.fsPath(path))
	if err != nil {
		return false
	}
	realFolder, err := filepath.EvalSymlinks(deps.fsPath(folder))
	if err != nil {
		realFolder = deps.fsPath(folder)
	}
	return underFolder(real, realFolder)
}

func underFolder(path, folder string) bool {
	folder = filepath.Clean(folder)
	return path == folder || strings.HasPrefix(path, folder+string(filepath.Separator))
}

func readUnitFile(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("it is not a file")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxUnitFile+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxUnitFile {
		return "", fmt.Errorf("it is larger than %d bytes", maxUnitFile)
	}
	return string(b), nil
}

// unitExecStarts returns the ExecStart values in the [Service] section of
// one unit file or drop-in, in order; "" is a reset. Lines ending in a
// backslash continue on the next line, and comment lines are skipped, as
// systemd reads them.
func unitExecStarts(body string) []string {
	var values []string
	section := ""
	pending := ""
	continued := false
	for _, raw := range strings.Split(body, "\n") {
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
			continue
		}
		if strings.HasSuffix(line, "\\") {
			pending += strings.TrimSuffix(line, "\\") + " "
			continued = true
			continue
		}
		full := strings.TrimSpace(pending + line)
		pending, continued = "", false
		if full == "" {
			continue
		}
		if strings.HasPrefix(full, "[") && strings.HasSuffix(full, "]") {
			section = strings.TrimSpace(full[1 : len(full)-1])
			continue
		}
		key, value, ok := strings.Cut(full, "=")
		if !ok || section != "Service" || strings.TrimSpace(key) != "ExecStart" {
			continue
		}
		values = append(values, strings.TrimSpace(value))
	}
	if continued {
		key, value, ok := strings.Cut(strings.TrimSpace(pending), "=")
		if ok && section == "Service" && strings.TrimSpace(key) == "ExecStart" {
			values = append(values, strings.TrimSpace(value))
		}
	}
	return values
}

// splitUnitCommand splits one ExecStart value into its words. It takes a
// leading "-" (failure is ignored) and words in plain double or single
// quotes, and expands %h to home and %% to %. Anything whose meaning
// depends on more than the file (other prefixes, escapes, variables, other
// specifiers, a second command after ";") is refused.
func splitUnitCommand(value, home string) ([]string, error) {
	value = strings.TrimSpace(value)
	for len(value) > 0 && strings.ContainsRune("-@:+!", rune(value[0])) {
		if value[0] != '-' {
			return nil, fmt.Errorf("it starts with %q, which AI-Intune does not read", value[0])
		}
		value = value[1:]
	}
	var words []string
	for i := 0; i < len(value); {
		c := value[i]
		if c == ' ' || c == '\t' {
			i++
			continue
		}
		var word strings.Builder
		quote := byte(0)
		if c == '"' || c == '\'' {
			quote = c
			i++
		}
		closed := quote == 0
		for i < len(value) {
			c = value[i]
			if quote != 0 && c == quote {
				closed = true
				i++
				break
			}
			if quote == 0 && (c == ' ' || c == '\t') {
				break
			}
			switch c {
			case '\\':
				return nil, errors.New("it uses a backslash escape")
			case '$':
				return nil, errors.New("it uses a $ variable")
			case '"', '\'':
				return nil, errors.New("it has a quote inside a word")
			case '%':
				if i+1 >= len(value) {
					return nil, errors.New("it ends with %")
				}
				switch value[i+1] {
				case 'h':
					word.WriteString(home)
				case '%':
					word.WriteByte('%')
				default:
					return nil, fmt.Errorf("it uses the specifier %%%c", value[i+1])
				}
				i += 2
				continue
			}
			word.WriteByte(c)
			i++
		}
		if !closed {
			return nil, errors.New("it has an unclosed quote")
		}
		if quote != 0 && i < len(value) && value[i] != ' ' && value[i] != '\t' {
			return nil, errors.New("it has text right after a closing quote")
		}
		if quote == 0 && word.String() == ";" {
			return nil, errors.New("it runs more than one command")
		}
		words = append(words, word.String())
	}
	if len(words) == 0 {
		return nil, errors.New("it is empty")
	}
	return words, nil
}
