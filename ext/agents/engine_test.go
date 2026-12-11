package agents_test

// PROTOTYPE (peer-proto, step five): dax-a2a linked into this package's
// tests, so its init sets agents.UnnamedPeer and DAX_TASK_ENGINE=peer
// runs every task call of these tests on the peer engine. The sessions
// here are built without dax-a2a among their extensions (options, in
// task_test.go): the hook keeps what it needs of its own.

import (
	_ "github.com/ChristopherDavenport/dax/ext/a2a"
)
