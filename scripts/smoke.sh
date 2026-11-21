#!/usr/bin/env bash
# Smoke test a running stack through the API gateway with real Keycloak
# tokens (password grant on the dev realm). Usage: scripts/smoke.sh [base_url]
set -euo pipefail

BASE="${1:-http://localhost:8080}"
KC="${KC_URL:-http://localhost:8180}/realms/orgcs/protocol/openid-connect/token"
PASS="${ORGCS_DEV_PASSWORD:-dev-password}"
fail() { echo "FAIL: $*" >&2; exit 1; }
need() { command -v "$1" >/dev/null || fail "missing dependency: $1"; }
need curl; need python3

token() {
  curl -fsS "$KC" -d grant_type=password -d client_id=orgcs-web -d username="$1" -d password="$PASS" \
    | python3 -c 'import json,sys; print(json.load(sys.stdin)["access_token"])'
}
api() { # api <user-token> <Service/Method> [json]
  curl -sS -X POST "$BASE/orgcs.api.v1.$2" -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -d "${3:-{\}}"
}
field() { python3 -c "import json,sys; d=json.load(sys.stdin); print(eval('d'+sys.argv[1]))" "$1"; }

echo "-> gateway health";          curl -fsS "$BASE/healthz" >/dev/null || fail "gateway down"
echo "-> keycloak login";          OP=$(token member1); VIEW=$(token viewer1); ADM=$(token admin)
echo "-> GetMe";                   [[ "$(api "$OP" IdentityService/GetMe | field "['principal']['username']")" == member1 ]] || fail GetMe
echo "-> invalid token rejected";  api "garbage" FleetService/ListRobots | grep -q unauthenticated || fail "bad token accepted"

echo "-> fleet online (waiting up to 60s)"
for i in $(seq 1 60); do
  n=$(api "$VIEW" FleetService/ListRobots | python3 -c 'import json,sys; print(sum(r.get("connectivity")=="CONNECTIVITY_ONLINE" for r in json.load(sys.stdin).get("robots",[])))')
  [[ "$n" -ge 4 ]] && break; sleep 1
done
[[ "$n" -ge 4 ]] || fail "only $n robots online"

echo "-> admin cannot drive";      api "$ADM" ControlService/AcquireLease '{"robotId":"ugv-001"}' | grep -q permission_denied || fail "admin got a lease"
echo "-> telemetry fresh";         [[ "$(api "$VIEW" TelemetryService/GetLatestStates '{"robotIds":["ugv-001"]}' | field "['states'][0]['freshness']")" == FRESHNESS_FRESH ]] || fail telemetry
echo "-> lease + stop"
LEASE=$(api "$OP" ControlService/AcquireLease '{"robotId":"ugv-002"}' | field "['lease']['leaseId']")
[[ "$(api "$OP" ControlService/IssueCommand "{\"robotId\":\"ugv-002\",\"stopMotion\":{}}" | field "['command']['status']")" == COMMAND_STATUS_APPLIED ]] || fail stop
api "$OP" ControlService/ReleaseLease "{\"leaseId\":\"$LEASE\"}" >/dev/null
echo "-> camera token";            api "$VIEW" MediaService/OpenCameraSession '{"robotId":"ugv-001","cameraId":"front"}' | grep -q '"room":"cam-ugv-001-front"' || fail camera
echo "-> mission create/publish/upload (checksum ACK from usv-001)"
RES=$(token member1)
POS=$(api "$VIEW" TelemetryService/GetLatestStates '{"robotIds":["usv-001"]}' | field "['states'][0]['state']['position']")
PLAN=$(POS="$POS" python3 -c '
import json, os, ast, time
p = ast.literal_eval(os.environ["POS"]); lat, lng = p["latitudeDeg"], p["longitudeDeg"]
wp = lambda dn, de: {"kind": "MISSION_ITEM_KIND_WAYPOINT", "position": {"latitudeDeg": lat + dn * 9e-6, "longitudeDeg": lng + de * 9e-6}}
print(json.dumps({"plan": {"name": "smoke-%d" % time.time(), "vehicleType": "VEHICLE_TYPE_USV", "robotId": "usv-001",
  "items": [wp(5, 5), wp(10, 0), {"kind": "MISSION_ITEM_KIND_RETURN_HOME"}]}}))')
MID=$(api "$RES" MissionService/CreateMission "$PLAN" | field "['mission']['missionId']")
VER=$(api "$RES" MissionService/PublishMission "{\"missionId\":\"$MID\",\"expectedRevision\":1}" | field "['version']['version']")
[[ "$(api "$OP" MissionService/UploadMission "{\"missionId\":\"$MID\",\"version\":$VER,\"robotId\":\"usv-001\"}" | field "['upload']['status']")" == UPLOAD_STATUS_ACKNOWLEDGED ]] || fail "mission upload"
echo "-> map tiles"
curl -fsS "$BASE/tiles/catalog" >/dev/null || fail "tile server down"
if curl -fsS "$BASE/tiles/catalog" | grep -q '"orgcs"'; then
  curl -fsS "$BASE/map/style/light.json" | grep -q "\"url\":\"$BASE/tiles/orgcs\"" || fail "style does not point at gateway"
  curl -fsS "$BASE/tiles/orgcs/14/13009/7212" -o /dev/null || fail "tile 14/13009/7212"
else
  echo "   (no basemap bundle yet: run 'make tiles')"
fi
echo "PASS: smoke test against $BASE"
