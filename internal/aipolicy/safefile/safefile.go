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
	ErrBusy        = errors.New("safefile: file in use")
	ErrNotEmpty    = errors.New("safefile: directory not empty")
	ErrLockTimeout = errors.New("safefile: lock timeout")
	ErrInvalidName = errors.New("safefile: invalid name")
)

// Path is a list of components below the root. Each must be non-empty,
// different from "." and "..", and contain neither "/" nor NUL.
type Path []string

// Rule permits a delegated user at Home and below it. On Unix this user
// is the owner of Home. Above Home only the root rule applies.
type Rule struct {
	Home Path
	// Owner is the delegated user's SID string on Windows, required
	// with a non-empty Home. On Unix it must be empty.
	Owner string
	// PrivateGroup (Unix) also accepts group write on a component the
	// delegated user owns at Home and below, when that user is not the
	// trusted owner and the group is the user's private group. Only the
	// Linux inbox rule sets it.
	PrivateGroup bool
}

// Allowed checks the owner and mode of one component under the current rule.
func Allowed(owner, trusted, homeOwner uint32, mode uint32, delegated bool) bool {
	return mode&0o022 == 0 && (owner == trusted || (delegated && owner == homeOwner))
}
