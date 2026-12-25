// Package usblink carries the requests of an app on an iPhone to serve over the
// USB cable, so that they need no network. Nothing has to be set up on either
// side.
//
// usbmuxd, which knows the iPhones on a computer's cables, lets the computer
// connect to a port of the phone, but not the phone to one of the computer. So
// serve opens connections in advance, and each waits until the app needs one.
// It begins with a line of serve, "serve-usb 1 NAME" with the computer's name.
// All that follows is HTTP, with the app as the client.
//
// Any app on the phone can wait at the port in place of the right one, or
// connect to it in place of serve. So this is for what may also cross a network
// without TLS, as a session of tests does.
//
// The package has both ends, NewPhone for the app and Listen for serve, and
// imports only the standard library.
package usblink

import "time"

const (
	// Port is where the phone waits for serve, on its loopback address, which
	// is where usbmuxd connects to.
	Port = 47217

	greeting    = "serve-usb 1 "
	maxGreeting = 300

	// idle is how many connections wait at once. HTTP clients keep their
	// connections, so they seldom need a new one, but may need a few together.
	idle = 4
	// retry is how long serve waits before it looks for a phone, or for the app
	// on it, again.
	retry = 2 * time.Second
	// patience is how long either end waits for the other.
	patience = 2 * time.Second
)
