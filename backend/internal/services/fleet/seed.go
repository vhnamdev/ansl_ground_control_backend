// Dev seed: registers the simulated robots and their owners at startup.

package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/platform/keycloak"
)

// seedFile is the JSON format of ORGCS_FLEET_SEED_FILE (see deploy/seed).
// Seeding only inserts robots that do not exist yet; it never overwrites
// edits made through the API.
type seedFile struct {
	Robots []struct {
		RobotID      string   `json:"robot_id"`
		DisplayName  string   `json:"display_name"`
		VehicleType  string   `json:"vehicle_type"` // "UGV" | "USV" | "UAV" | "QUADRUPED"
		Model        string   `json:"model"`
		Site         string   `json:"site"`
		AccessGroups []string `json:"access_groups"` // deprecated, ignored
		Tags         []string `json:"tags"`
		// Owner username (a member). Applied only if the robot has no owner.
		Owner  string `json:"owner"`
		Shares []struct {
			Username string `json:"username"`
			Level    string `json:"level"` // "view" | "drive"
		} `json:"shares"`
	} `json:"robots"`
}

func parseVehicleType(s string) (urpv1.VehicleType, error) {
	v, ok := urpv1.VehicleType_value["VEHICLE_TYPE_"+strings.ToUpper(strings.TrimSpace(s))]
	if !ok || v == 0 {
		return 0, fmt.Errorf("unknown vehicle_type %q (want UGV, USV, UAV or QUADRUPED)", s)
	}
	return urpv1.VehicleType(v), nil
}

func (s *Service) seed(ctx context.Context, path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var f seedFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	inserted := 0
	for _, r := range f.Robots {
		vt, err := parseVehicleType(r.VehicleType)
		if err != nil {
			return fmt.Errorf("robot %q: %w", r.RobotID, err)
		}
		if err := validateRegistration(r.RobotID, r.DisplayName, vt); err != nil {
			return fmt.Errorf("robot %q: %w", r.RobotID, err)
		}
		if _, exists := s.get(r.RobotID); !exists {
			rec, err := s.store.insert(ctx, &apiv1.Robot{
				RobotId: r.RobotID, DisplayName: r.DisplayName, VehicleType: vt, Model: r.Model,
				Site: r.Site, Tags: r.Tags,
			})
			if err != nil && !errors.Is(err, errExists) {
				return err
			}
			if err == nil {
				s.mu.Lock()
				s.liveMu.Lock()
				s.live.init(rec.GetRobotId(), false)
				rec.Connectivity = s.live.get(rec.GetRobotId())
				s.liveMu.Unlock()
				s.robots[rec.GetRobotId()] = rec
				s.mu.Unlock()
				inserted++
			}
		}
		if r.Owner == "" {
			continue
		}
		// Owner only when none is set: a later transfer or the owner's own
		// sharing choices are never undone by a restart.
		sub, err := s.resolveRetry(ctx, r.Owner)
		if err != nil {
			return fmt.Errorf("robot %q owner %q: %w", r.RobotID, r.Owner, err)
		}
		rec, changed, err := s.store.setOwnerIfNone(ctx, r.RobotID, sub, r.Owner)
		if err != nil {
			return err
		}
		if !changed {
			continue
		}
		for _, sh := range r.Shares {
			lvl := apiv1.AccessLevel_ACCESS_LEVEL_VIEW
			if strings.EqualFold(sh.Level, "drive") {
				lvl = apiv1.AccessLevel_ACCESS_LEVEL_DRIVE
			}
			gsub, err := s.resolveRetry(ctx, sh.Username)
			if err != nil {
				return fmt.Errorf("robot %q share %q: %w", r.RobotID, sh.Username, err)
			}
			if rec, err = s.store.grant(ctx, r.RobotID, gsub, sh.Username, lvl, "seed"); err != nil {
				return err
			}
		}
		s.mu.Lock()
		s.robots[r.RobotID] = s.withRuntime(rec)
		s.mu.Unlock()
	}
	s.log.Info("fleet seed applied", "file", path, "inserted", inserted)
	return nil
}

// resolveRetry resolves a username, waiting up to 90 s for the directory
// (Keycloak may still be starting when the fleet service boots).
func (s *Service) resolveRetry(ctx context.Context, username string) (string, error) {
	deadline := time.Now().Add(90 * time.Second)
	for {
		sub, err := s.dir.Resolve(ctx, username)
		if err == nil || time.Now().After(deadline) || errors.Is(err, keycloak.ErrNotFound) {
			return sub, err
		}
		s.log.Warn("waiting for account directory", "username", username, "err", err)
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}

// withRuntime carries liveness and announce data from the in-memory robot
// onto a freshly loaded row. Callers hold s.mu.
func (s *Service) withRuntime(stored *apiv1.Robot) *apiv1.Robot {
	if cur, ok := s.robots[stored.GetRobotId()]; ok {
		if stored.GetIdentity() == nil {
			stored.Identity = cur.GetIdentity()
		}
		if stored.GetCapabilities() == nil {
			stored.Capabilities = cur.GetCapabilities()
		}
		stored.Connectivity = cur.GetConnectivity()
	}
	return stored
}
