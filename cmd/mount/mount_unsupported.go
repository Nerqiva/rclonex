//go:build !linux

// Package mount implements a FUSE mounting system for rclonex remotes.
//
// Build for mount for unsupported platforms to stop go complaining
// about "no buildable Go source files".
package mount
