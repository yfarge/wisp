// Package desktop owns the desktop channel, which delivers through
// gateway/notify, and its event consumer: wispd posts each
// notification.requested, best effort, skipping one too late to matter.
package desktop
