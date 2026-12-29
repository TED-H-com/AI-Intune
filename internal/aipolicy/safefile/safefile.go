// Package safefile provides descriptor-relative access to the fixed policy
// paths. A walk checks each component without following symbolic links.
package safefile

import "errors"

// State is the typed result of looking at one path (SDS 8.4).
type State string

const (
	OK                State = "ok" // OpenDir success only
	Regular           State = "regular"
	Absent            State = "absent"
	Symlink           State = "symlink"
	Alias             State = "alias"
	NotRegular        State = "not_regular"
	TooLarge          State = "too_large"
	Unreadable        State = "unreadable"
	UnsafePermissions State = "unsafe_permissions"
)

const MaxBytes = 64 << 10

var (
	ErrExist       = errors.New("safefile: name exists")
	ErrNotExist    = errors.New("safefile: name does not exist")
	ErrLockTimeout = errors.New("safefile: lock timeout")
	ErrInvalidName = errors.New("safefile: invalid name")
)

// Path is a list of components below the root. Each must be non-empty,
// different from "." and "..", and contain neither "/" nor NUL.
type Path []string

// Rule requires the trusted owner throughout the walk. At a non-empty Home
// and below it, the owner of Home is also allowed. Neither rule permits
// group or other writes.
type Rule struct {
	Home Path
}

// Allowed checks the owner and mode of one component under the current rule.
func Allowed(owner, trusted, homeOwner uint32, mode uint32, delegated bool) bool {
	return mode&0o022 == 0 && (owner == trusted || (delegated && owner == homeOwner))
}
