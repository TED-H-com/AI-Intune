package probe

import "golang.org/x/sys/unix"

func bootID() string {
	value, err := unix.Sysctl("kern.bootsessionuuid")
	if err != nil {
		return ""
	}
	return darwinBootID(value)
}
