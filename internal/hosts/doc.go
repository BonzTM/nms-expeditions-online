// Package hosts owns the hosts file on disk: read it, change it with the same mode, owner
// and access rights, and clear the DNS cache of Windows. Linux gets a new file through a
// rename. Windows, and a file that is a mount, are written in place. The text rules are
// in core/hostsblock.
package hosts
