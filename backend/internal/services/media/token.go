// LiveKit access tokens (HS256 JWTs) for camera viewers and publishers.

package media

import (
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// LiveKit access tokens are HS256 JWTs signed with the API secret.
// Reference: https://docs.livekit.io/home/get-started/authentication/
// Implemented directly (a few lines) instead of importing the LiveKit server
// SDK and its large dependency tree.

// VideoGrant is the subset of LiveKit grants this platform issues.
type VideoGrant struct {
	Room           string `json:"room"`
	RoomJoin       bool   `json:"roomJoin"`
	CanPublish     bool   `json:"canPublish"`
	CanSubscribe   bool   `json:"canSubscribe"`
	CanPublishData bool   `json:"canPublishData"`
	Hidden         bool   `json:"hidden,omitempty"`
}

type liveKitClaims struct {
	jwt.RegisteredClaims
	Name  string     `json:"name,omitempty"`
	Video VideoGrant `json:"video"`
}

// signToken issues a LiveKit token for identity with grant, valid for ttl.
func signToken(apiKey, apiSecret, identity, name string, grant VideoGrant, ttl time.Duration, now time.Time) (string, time.Time, error) {
	if apiKey == "" || apiSecret == "" {
		return "", time.Time{}, errors.New("livekit api key/secret not configured")
	}
	exp := now.Add(ttl)
	claims := liveKitClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    apiKey,
			Subject:   identity,
			NotBefore: jwt.NewNumericDate(now.Add(-5 * time.Second)),
			ExpiresAt: jwt.NewNumericDate(exp),
		},
		Name:  name,
		Video: grant,
	}
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(apiSecret))
	return tok, exp, err
}

// Room names one LiveKit room per camera, so a token can never grant more
// than a single camera stream.
func Room(robotID, cameraID string) string { return "cam-" + robotID + "-" + cameraID }

// PublisherIdentity is the participant identity used by the robot camera.
func PublisherIdentity(robotID, cameraID string) string { return "robot:" + robotID + ":" + cameraID }
