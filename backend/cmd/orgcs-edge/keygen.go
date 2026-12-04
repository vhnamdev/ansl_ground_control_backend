// `orgcs-edge keygen`: creates a robot nkey seed file and prints its public key.

package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/nats-io/nkeys"
)

// runKeygen writes a new NATS user nkey seed (or, with --account, the
// account seed that signs auth-callout answers: scripts/gen-secrets.sh) to path (mode 0600, refuses to
// overwrite) and prints the public key, which is the only part the server
// stores (scripts/enroll-robot.sh). The seed never leaves the robot's env
// bundle: unlike a password, the server cannot leak it.
func runKeygen(args []string) error {
	create := nkeys.CreateUser
	if len(args) == 2 && args[0] == "--account" {
		create, args = nkeys.CreateAccount, args[1:]
	}
	if len(args) != 1 {
		return errors.New("usage: orgcs-edge keygen [--account] <seed-file>")
	}
	seed, pub, err := generateNKey(create)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(args[0], os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(seed, '\n')); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Println(pub)
	return nil
}

func generateNKey(create func() (nkeys.KeyPair, error)) ([]byte, string, error) {
	kp, err := create()
	if err != nil {
		return nil, "", err
	}
	seed, err := kp.Seed()
	if err != nil {
		return nil, "", err
	}
	pub, err := kp.PublicKey()
	if err != nil {
		return nil, "", err
	}
	return seed, pub, nil
}
