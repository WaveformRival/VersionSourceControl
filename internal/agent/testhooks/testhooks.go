// Package testhooks holds the points where tests inject failures into the
// agent (01 §6, 08 §2). The variables are nil except in tests.
package testhooks

var (
	// AfterCommitPost runs after the server accepted a commit and before
	// state.db learns of it; an error stops the agent there.
	AfterCommitPost func() error
	// BeforeUploadRead runs before a file is read to be uploaded.
	BeforeUploadRead func(abs string)
)
