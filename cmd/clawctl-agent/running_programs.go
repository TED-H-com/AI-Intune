package main

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// On Windows a running program holds its .exe open, so deleting the folder
// it runs from removes everything else in the folder and then stops at that
// file, which leaves half an app behind. Before a Windows removal deletes
// anything, the Agent lists running processes and refuses while one runs
// from the folder, naming it, so nothing changes until the user closes it.
//
// The check matches the process's program file. A process that only loads a
// library from the folder, or has it as its working folder, is not found.

// runningProgram is one running process and the program file it runs.
type runningProgram struct {
	pid  uint32
	path string
}

// runningProgramsListed bounds how many programs the refusal names.
const runningProgramsListed = 3

// runningFromFolder returns the programs whose file is inside root, compared
// without letter case as Windows compares paths, sorted by process id.
func runningFromFolder(programs []runningProgram, root string) []runningProgram {
	root = strings.TrimRight(strings.ToLower(filepath.Clean(windowsSlashes(root))), `\`)
	if root == "" || root == "." {
		return nil
	}
	var found []runningProgram
	for _, p := range programs {
		path := strings.ToLower(filepath.Clean(windowsSlashes(p.path)))
		if strings.HasPrefix(path, root+`\`) {
			found = append(found, p)
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].pid < found[j].pid })
	return found
}

func windowsSlashes(path string) string { return strings.ReplaceAll(path, "/", `\`) }

// runningProgramsDetail is the refusal: which programs run from the folder
// and what to do.
func runningProgramsDetail(title string, found []runningProgram) string {
	names := make([]string, 0, runningProgramsListed+1)
	for i, p := range found {
		if i == runningProgramsListed {
			names = append(names, fmt.Sprintf("%d more", len(found)-runningProgramsListed))
			break
		}
		base := p.path[strings.LastIndexAny(p.path, `\/`)+1:]
		names = append(names, fmt.Sprintf("%s (process %d)", base, p.pid))
	}
	verb := "is"
	if len(found) > 1 {
		verb = "are"
	}
	return fmt.Sprintf("%s %s running from AI-Intune's %s folder, so %s was not removed and nothing was deleted. "+
		"Close it, then remove %s again.", joinNames(names), verb, title, title, title)
}

func joinNames(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	case 2:
		return names[0] + " and " + names[1]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}
