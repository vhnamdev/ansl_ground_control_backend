// NATS auth callout: admits robots by their registered nkey and kicks them
// when they are revoked or quarantined.

package fleet

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
)

// Robot keys through NATS auth callout. Robots enrolled with
// SetRobotKey are not in deploy/nats/auth.conf: the server asks this service
// on $SYS.REQ.USER.AUTH, and it answers with a user JWT carrying the robot's
// permissions, or an error.
//
// A key this service does not know is refused only after unknownKeyDelay:
// the server takes the first answer, so another fleet process that does know
// the key (an integration test next to the dev stack, a replica on another
// database during migration) still wins, and the client gets a clean
// "authorization violation" instead of a timeout.

const (
	calloutSubject = "$SYS.REQ.USER.AUTH"
	// Issued JWTs expire; the robot reconnects and is checked again. The kick
	// is the primary revocation path, this is the backstop (HAZARD_ANALYSIS H7).
	robotJWTTTL = time.Hour
	// Well under the server's 2 s callout timeout.
	unknownKeyDelay = 400 * time.Millisecond
)

type callout struct {
	s      *Service
	issuer nkeys.KeyPair
	sys    *nats.Conn // system account; nil disables kicks
}

// startCallout subscribes the responder. seed empty → disabled.
func (s *Service) startCallout(nc *nats.Conn, seed string, sys *nats.Conn) error {
	if seed == "" {
		s.log.Warn("NATS auth callout disabled (ORGCS_NATS_CALLOUT_SEED unset): robots can only use static users")
		return nil
	}
	kp, err := nkeys.FromSeed([]byte(seed))
	if err != nil {
		return fmt.Errorf("ORGCS_NATS_CALLOUT_SEED: %w", err)
	}
	if pub, _ := kp.PublicKey(); !nkeys.IsValidPublicAccountKey(pub) {
		return errors.New("ORGCS_NATS_CALLOUT_SEED must be an account seed (SA...)")
	}
	s.callout = &callout{s: s, issuer: kp, sys: sys}
	_, err = nc.Subscribe(calloutSubject, s.callout.handle)
	return err
}

// RobotPermissions are identical to robot_perms in scripts/gen-nats-robots.sh.
func robotPermissions(uc *jwt.UserClaims, id string) {
	p := "robot." + id + "."
	uc.Pub.Allow.Add(p + ">")
	uc.Pub.Deny.Add(p+"control.lease", p+"control.setpoint", p+"control.command", p+"mission.upload", p+"config.apply", p+"logs.>")
	uc.Sub.Allow.Add(p+"control.lease", p+"control.setpoint", p+"control.command", p+"mission.upload", p+"config.apply", p+"logs.*", "_INBOX."+id+".>")
	uc.Resp = &jwt.ResponsePermission{MaxMsgs: 1}
}

// robotUserName is the NATS user name of a callout-admitted robot (CONNZ filter).
func robotUserName(id string) string { return "robot:" + id }

func (c *callout) handle(m *nats.Msg) {
	req, err := jwt.DecodeAuthorizationRequestClaims(string(m.Data))
	if err != nil {
		c.s.log.Warn("auth callout: bad request", "err", err)
		return
	}
	pub := req.ConnectOptions.Nkey
	if pub == "" || !nkeys.IsValidPublicUserKey(pub) {
		return // password users are not ours
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	id, err := c.s.store.robotForKey(ctx, pub)
	if err != nil {
		c.s.log.Error("auth callout: key lookup failed", "err", err)
		return
	}
	if id == "" {
		time.AfterFunc(unknownKeyDelay, func() { c.respond(m, req, "", errors.New("unknown robot key")) })
		return
	}
	deny := func(reason string) {
		c.s.log.Warn("robot connection refused", "robot_id", id, "reason", reason)
		c.respond(m, req, "", errors.New(reason))
	}
	if err := verifyNonce(pub, req.ClientInformation.Nonce, req.ConnectOptions.SignedNonce); err != nil {
		deny("bad nonce signature")
		return
	}
	r, ok := c.s.get(id)
	switch {
	case !ok:
		deny("robot not registered")
		return
	case !r.GetEnabled():
		deny("robot is quarantined")
		return
	case r.GetOwnerSubject() == "":
		deny("robot has no owner")
		return
	}
	uc := jwt.NewUserClaims(req.UserNkey)
	uc.Name = robotUserName(id)
	uc.Audience = "$G" // server-config (non-operator) mode: the global account
	uc.Expires = time.Now().Add(robotJWTTTL).Unix()
	robotPermissions(uc, id)
	tok, err := uc.Encode(c.issuer)
	if err != nil {
		c.s.log.Error("auth callout: encode", "err", err)
		return
	}
	c.respond(m, req, tok, nil)
}

func (c *callout) respond(m *nats.Msg, req *jwt.AuthorizationRequestClaims, userJWT string, denyErr error) {
	rc := jwt.NewAuthorizationResponseClaims(req.UserNkey)
	rc.Audience = req.Server.ID
	if denyErr != nil {
		rc.Error = denyErr.Error()
	} else {
		rc.Jwt = userJWT
	}
	tok, err := rc.Encode(c.issuer)
	if err != nil {
		c.s.log.Error("auth callout: encode response", "err", err)
		return
	}
	_ = m.Respond([]byte(tok))
}

func verifyNonce(pub, nonce, signed string) error {
	kp, err := nkeys.FromPublicKey(pub)
	if err != nil {
		return err
	}
	sig, err := base64.RawURLEncoding.DecodeString(signed)
	if err != nil {
		if sig, err = base64.StdEncoding.DecodeString(signed); err != nil {
			return err
		}
	}
	return kp.Verify([]byte(nonce), sig)
}

// kick disconnects every live connection of a callout-admitted robot on
// every server. Returns how many were closed.
func (c *callout) kick(robotID string) (int, error) {
	if c == nil || c.sys == nil {
		return 0, errors.New("no system-account connection (ORGCS_NATS_SYS_PASSWORD)")
	}
	type connz struct {
		Server struct {
			ID string `json:"id"`
		} `json:"server"`
		Data struct {
			Total int `json:"total"`
			Conns []struct {
				Cid  uint64 `json:"cid"`
				User string `json:"authorized_user"`
			} `json:"connections"`
		} `json:"data"`
	}
	// CONNZ's own "user" filter does not match callout users; page through
	// authenticated connections and match authorized_user here.
	const page = 1024
	kicked := 0
	var errs []string
	for offset := 0; ; offset += page {
		inbox := c.sys.NewRespInbox()
		sub, err := c.sys.SubscribeSync(inbox)
		if err != nil {
			return kicked, err
		}
		q, _ := json.Marshal(map[string]any{"auth": true, "offset": offset, "limit": page})
		if err := c.sys.PublishRequest("$SYS.REQ.SERVER.PING.CONNZ", inbox, q); err != nil {
			_ = sub.Unsubscribe()
			return kicked, err
		}
		more := false
		deadline := time.Now().Add(750 * time.Millisecond)
		for {
			msg, err := sub.NextMsg(time.Until(deadline))
			if err != nil {
				break // timeout: every server answered (or never will)
			}
			var z connz
			if json.Unmarshal(msg.Data, &z) != nil {
				continue
			}
			if z.Data.Total > offset+page {
				more = true
			}
			for _, cn := range z.Data.Conns {
				if cn.User != robotUserName(robotID) {
					continue
				}
				b, _ := json.Marshal(map[string]uint64{"cid": cn.Cid})
				if _, err := c.sys.Request("$SYS.REQ.SERVER."+z.Server.ID+".KICK", b, 2*time.Second); err != nil {
					errs = append(errs, err.Error())
					continue
				}
				kicked++
			}
		}
		_ = sub.Unsubscribe()
		if !more {
			break
		}
	}
	if len(errs) > 0 {
		return kicked, errors.New(strings.Join(errs, "; "))
	}
	return kicked, nil
}

// disconnectRobot kicks the robot and records what happened.
func (s *Service) disconnectRobot(robotID, why string) {
	n, err := s.callout.kick(robotID)
	if err != nil {
		s.log.Error("robot kick failed (its JWT still expires within 1 h)", "robot_id", robotID, "why", why, "err", err)
		return
	}
	s.log.Info("robot disconnected", "robot_id", robotID, "why", why, "connections", n)
}
