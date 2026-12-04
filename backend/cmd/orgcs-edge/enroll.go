package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"github.com/nats-io/nkeys"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
	"github.com/ansl/ground-control/backend/internal/urp"
)

var enrollmentHTTPClient = http.DefaultClient

func runEnroll(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("enroll", flag.ContinueOnError)
	server := fs.String("server", "", "Ground Control API base URL")
	code := fs.String("code", "", "one-time enrollment code")
	out := fs.String("out", "/etc/orgcs", "configuration directory")
	force := fs.Bool("force", false, "replace an existing nkey seed")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*server) == "" || strings.TrimSpace(*code) == "" {
		return errors.New("usage: orgcs-edge enroll --server <url> --code <code> [--out /etc/orgcs] [--force]")
	}
	if err := os.MkdirAll(*out, 0o750); err != nil {
		return err
	}
	// A prior enrollment conventionally uses <robot-id>.nk. Check all seeds
	// before consuming the one-time server code.
	if !*force {
		matches, err := filepath.Glob(filepath.Join(*out, "*.nk"))
		if err != nil {
			return err
		}
		if len(matches) > 0 {
			return fmt.Errorf("seed already exists at %s; use --force to replace it", matches[0])
		}
	}
	seed, pub, err := generateNKey(nkeys.CreateUser)
	if err != nil {
		return err
	}
	client := apiv1connect.NewEnrollmentServiceClient(enrollmentHTTPClient, strings.TrimRight(*server, "/"))
	res, err := client.Enroll(ctx, connect.NewRequest(&apiv1.EnrollRequest{Code: *code, PublicNkey: pub}))
	if err != nil {
		return fmt.Errorf("enroll: %w", err)
	}
	robotID := res.Msg.GetRobotId()
	if robotID == "" || len(res.Msg.GetNatsUrls()) == 0 {
		return errors.New("enroll: server returned incomplete configuration")
	}
	if err := urp.CheckRobotID(robotID); err != nil {
		return fmt.Errorf("enroll: server returned invalid robot id: %w", err)
	}
	seedPath := filepath.Join(*out, robotID+".nk")
	if err := writeEnrollmentSeed(seedPath, append(seed, '\n'), *force); err != nil {
		return err
	}
	caPath := filepath.Join(*out, "nats-ca.pem")
	values := map[string]string{
		"ORGCS_EDGE_ROBOT_ID":  robotID,
		"ORGCS_NATS_URL":       strings.Join(res.Msg.GetNatsUrls(), ","),
		"ORGCS_NATS_NKEY_FILE": seedPath,
		"ORGCS_NATS_CA_FILE":   caPath,
	}
	if err := writeAtomicFile(caPath, []byte(res.Msg.GetNatsCaPem()), 0o644); err != nil {
		return err
	}
	if err := updateEdgeEnv(filepath.Join(*out, "edge.env"), values); err != nil {
		return err
	}
	fmt.Printf("enrolled %s; configuration written to %s\n", robotID, *out)
	return nil
}

var enrollmentEnvKeys = []string{
	"ORGCS_EDGE_ROBOT_ID",
	"ORGCS_NATS_URL",
	"ORGCS_NATS_NKEY_FILE",
	"ORGCS_NATS_CA_FILE",
}

func updateEdgeEnv(path string, values map[string]string) error {
	existing, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if errors.Is(err, os.ErrNotExist) {
		existing = []byte("# Set adapter options before starting orgcs-edge: ORGCS_EDGE_ADAPTER, ORGCS_EDGE_VEHICLE, ORGCS_EDGE_MAVLINK_ENDPOINT, ORGCS_EDGE_MAVLINK_CONTROL.\n")
	}
	return writeAtomicFile(path, mergeEdgeEnv(existing, values), 0o600)
}

func mergeEdgeEnv(existing []byte, values map[string]string) []byte {
	text := string(existing)
	lines := strings.Split(text, "\n")
	if strings.HasSuffix(text, "\n") {
		lines = lines[:len(lines)-1]
	}
	seen := make(map[string]bool, len(enrollmentEnvKeys))
	out := make([]string, 0, len(lines)+len(enrollmentEnvKeys))
	for _, line := range lines {
		key, _, ok := strings.Cut(strings.TrimSpace(strings.TrimSuffix(line, "\r")), "=")
		key = strings.TrimSpace(strings.TrimPrefix(key, "export "))
		if _, managed := values[key]; managed && ok {
			if !seen[key] {
				out = append(out, key+"="+strconv.Quote(values[key]))
				seen[key] = true
			}
			continue
		}
		out = append(out, line)
	}
	for _, key := range enrollmentEnvKeys {
		if !seen[key] {
			out = append(out, key+"="+strconv.Quote(values[key]))
		}
	}
	return []byte(strings.Join(out, "\n") + "\n")
}

func writeEnrollmentSeed(path string, data []byte, force bool) error {
	if force {
		return writeAtomicFile(path, data, 0o600)
	}
	return writeEnrollmentFile(path, data, 0o600)
}

func writeEnrollmentFile(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if err := f.Chmod(mode); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func writeAtomicFile(path string, data []byte, mode os.FileMode) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		_ = f.Close()
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()
	if err = f.Chmod(mode); err != nil {
		return err
	}
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		return err
	}
	return nil
}
