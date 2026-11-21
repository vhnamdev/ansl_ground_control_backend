// Command stress drives a running stack (make up) hard and checks that it
// stays correct under load, not only that it stays up.
//
//	go run ./test/stress -robots 300 -streams 300 -duration 60s
//	go run ./test/stress -scenario lease,mission,isolation
//	go run ./test/stress -cleanup            # remove stress-* robots afterwards
//
// Scenarios (default: all, in this order):
//
//	fleet      N simulated robots at 10 Hz join; all must be ONLINE
//	streams    M browser-like WatchTelemetry + WatchFleet streams: delivery, age
//	api        C workers hammer read RPCs: latency percentiles, error codes
//	lease      many operators race for the same robots: exactly one holder each;
//	           then 20 Hz setpoints on every held robot
//	mission    concurrent uploads to one robot: one active version, rest superseded;
//	           duplicate MISSION_START is not executed twice
//	isolation  ownership under load (spec §7.2): viewer1 sees exactly the robots
//	           shared with it, member2 never sees member1's unshared robots
//	           (polling + streams), member2 can lease a DRIVE-shared robot,
//	           admin sees every robot and cannot lease
//	chaos      restart NATS, then telemetry, then Postgres while streams run:
//	           measure recovery, check no stuck lease
//
// Simulated robots connect with the all-in-one service user (dev only) and
// are registered at site "stress": member1 owns the first half, member2 the
// second; member1 shares the first quarter VIEW with viewer1 and the next
// tenth DRIVE with member2 (200 robots: 001-100 member1, 101-200 member2,
// 001-050 viewer1, 051-060 member2 drive).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapters/simulator"
	"github.com/ansl/ground-control/backend/internal/edge/agent"
	"github.com/ansl/ground-control/backend/internal/geo"
)

var (
	apiURL   = flag.String("api", "http://localhost:8080", "gateway URL")
	kcURL    = flag.String("kc", "http://localhost:8180/realms/orgcs/protocol/openid-connect/token", "Keycloak token endpoint")
	natsURL  = flag.String("nats", "nats://localhost:4222", "NATS URL for simulated robots")
	natsPass = flag.String("nats-password", os.Getenv("ORGCS_NATS_SERVICE_PASSWORD"), "orgcs-svc password (dev)")
	nRobots  = flag.Int("robots", 200, "simulated robots")
	nStreams = flag.Int("streams", 200, "concurrent browser streams")
	workers  = flag.Int("workers", 64, "concurrent API workers")
	duration = flag.Duration("duration", 45*time.Second, "length of timed phases")
	scenario = flag.String("scenario", "fleet,streams,api,lease,mission,isolation,chaos", "comma list")
	compose  = flag.String("compose", "docker compose -f ../deploy/compose/docker-compose.yml --env-file ../.env", "compose command (chaos)")
	cleanup  = flag.Bool("cleanup", false, "delete stress-* robots from the registry and exit")
	hold     = flag.Bool("hold", false, "after the scenarios, keep the simulated robots running until killed "+
		"(run robots in one process and the load in another, so the load generator cannot starve them)")
)

var home = geo.Point{Lat: 21.0300, Lng: 105.8500}

func main() {
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if *cleanup {
		must(doCleanup())
		return
	}
	s := newStack()
	want := map[string]bool{}
	for _, x := range strings.Split(*scenario, ",") {
		want[strings.TrimSpace(x)] = true
	}
	ids := make([]string, *nRobots)
	for i := range ids {
		ids[i] = fmt.Sprintf("stress-%03d", i+1)
	}
	half := len(ids) / 2
	f := &fleetPlan{all: ids, m1: ids[:half], m2: ids[half:]}
	f.viewShare = f.m1[:half/2]
	f.driveShare = f.m1[half/2 : half/2+max(1, half/10)]
	failures := 0
	run := func(name string, fn func() error) {
		if !want[name] {
			return
		}
		fmt.Printf("\n=== %s\n", name)
		t0 := time.Now()
		if err := fn(); err != nil {
			failures++
			fmt.Printf("FAIL %s (%s): %v\n", name, time.Since(t0).Round(time.Millisecond), err)
			return
		}
		fmt.Printf("PASS %s (%s)\n", name, time.Since(t0).Round(time.Millisecond))
	}
	// Robots run for the whole session.
	run("fleet", func() error { return s.fleet(ctx, log, f) })
	run("streams", func() error { return s.streams(ctx, f.viewShare) })
	run("api", func() error { return s.api(ctx, f.m1) })
	run("lease", func() error { return s.lease(ctx, f.driveShare) })
	run("mission", func() error { return s.mission(ctx, f.m1) })
	run("isolation", func() error { return s.isolation(ctx, f) })
	run("chaos", func() error { return s.chaos(ctx, f) })
	if *hold {
		fmt.Println("\nholding robots; Ctrl-C to stop")
		<-ctx.Done()
	}
	if failures > 0 {
		fmt.Printf("\n%d scenario(s) FAILED\n", failures)
		os.Exit(1)
	}
	fmt.Println("\nall scenarios passed")
}

// ---------------------------------------------------------------- clients --

type client struct {
	user  string
	fleet apiv1connect.FleetServiceClient
	tel   apiv1connect.TelemetryServiceClient
	ctl   apiv1connect.ControlServiceClient
	mis   apiv1connect.MissionServiceClient
	me    apiv1connect.IdentityServiceClient
	mu    sync.Mutex
	token string
	exp   time.Time
}

// fleetPlan: who owns and sees which stress robot.
type fleetPlan struct {
	all, m1, m2           []string
	viewShare, driveShare []string // member1 → viewer1 VIEW, member1 → member2 DRIVE
}

type stack struct {
	http    *http.Client
	mu      sync.Mutex
	clients map[string]*client
}

func newStack() *stack {
	tr := &http.Transport{MaxIdleConns: 2000, MaxIdleConnsPerHost: 2000, MaxConnsPerHost: 0, IdleConnTimeout: 90 * time.Second}
	return &stack{http: &http.Client{Transport: tr}, clients: map[string]*client{}}
}

func (s *stack) as(user string) *client {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.clients[user]; ok {
		return c
	}
	c := &client{user: user}
	auth := connect.WithInterceptors(c)
	c.fleet = apiv1connect.NewFleetServiceClient(s.http, *apiURL, auth)
	c.tel = apiv1connect.NewTelemetryServiceClient(s.http, *apiURL, auth)
	c.ctl = apiv1connect.NewControlServiceClient(s.http, *apiURL, auth)
	c.mis = apiv1connect.NewMissionServiceClient(s.http, *apiURL, auth)
	c.me = apiv1connect.NewIdentityServiceClient(s.http, *apiURL, auth)
	s.clients[user] = c
	return c
}

// Bearer returns a cached Keycloak token (password grant, dev realm).
func (c *client) bearer() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && time.Until(c.exp) > 30*time.Second {
		return c.token
	}
	resp, err := http.PostForm(*kcURL, url.Values{"grant_type": {"password"}, "client_id": {"orgcs-web"},
		"username": {c.user}, "password": {"dev-password"}})
	must(err)
	defer resp.Body.Close()
	var t struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	must(json.NewDecoder(resp.Body).Decode(&t))
	if t.AccessToken == "" {
		panic("no token for " + c.user)
	}
	c.token, c.exp = t.AccessToken, time.Now().Add(time.Duration(t.ExpiresIn)*time.Second)
	return c.token
}

func (c *client) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		req.Header().Set("Authorization", "Bearer "+c.bearer())
		return next(ctx, req)
	}
}
func (c *client) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return func(ctx context.Context, spec connect.Spec) connect.StreamingClientConn {
		conn := next(ctx, spec)
		conn.RequestHeader().Set("Authorization", "Bearer "+c.bearer())
		return conn
	}
}
func (c *client) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

// ---------------------------------------------------------------- metrics --

type lat struct {
	mu   sync.Mutex
	d    []time.Duration
	errs map[string]int
}

func newLat() *lat { return &lat{errs: map[string]int{}} }
func (l *lat) add(d time.Duration, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err != nil {
		l.errs[connect.CodeOf(err).String()]++
		return
	}
	l.d = append(l.d, d)
}
func (l *lat) report(name string) (p99 time.Duration, okN, errN int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	sort.Slice(l.d, func(i, j int) bool { return l.d[i] < l.d[j] })
	q := func(p float64) time.Duration {
		if len(l.d) == 0 {
			return 0
		}
		return l.d[int(math.Min(float64(len(l.d)-1), p*float64(len(l.d))))]
	}
	for _, n := range l.errs {
		errN += n
	}
	fmt.Printf("  %-28s ok=%-7d p50=%-8s p95=%-8s p99=%-8s max=%-8s errors=%v\n", name, len(l.d),
		q(.5).Round(100*time.Microsecond), q(.95).Round(100*time.Microsecond), q(.99).Round(100*time.Microsecond),
		q(1).Round(100*time.Microsecond), l.errs)
	return q(.99), len(l.d), errN
}

// ------------------------------------------------------------------ fleet --

func (s *stack) fleet(ctx context.Context, log *slog.Logger, f *fleetPlan) error {
	admin := s.as("admin")
	t0 := time.Now()
	owners := map[string]string{}
	for _, id := range f.m1 {
		owners[id] = "member1"
	}
	for _, id := range f.m2 {
		owners[id] = "member2"
	}
	var reg sync.WaitGroup
	sem := make(chan struct{}, 16)
	var regErr atomic.Value
	for _, id := range f.all {
		reg.Add(1)
		sem <- struct{}{}
		go func() {
			defer reg.Done()
			defer func() { <-sem }()
			_, err := s.as(owners[id]).fleet.RegisterRobot(ctx, connect.NewRequest(&apiv1.RegisterRobotRequest{
				RobotId: id, DisplayName: "Stress " + id, VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV,
				Model: "sim-diffdrive-ugv", Site: "stress", Tags: []string{"stress"},
			}))
			if connect.CodeOf(err) == connect.CodeAlreadyExists {
				// Left over from an earlier run: make sure the planned member owns it.
				_, err = admin.fleet.TransferRobot(ctx, connect.NewRequest(&apiv1.TransferRobotRequest{
					RobotId: id, NewOwnerUsername: owners[id], Reason: "stress setup"}))
			}
			if err != nil {
				regErr.Store(fmt.Errorf("%s: %w", id, err))
			}
		}()
	}
	reg.Wait()
	if e, _ := regErr.Load().(error); e != nil {
		return fmt.Errorf("register: %w", e)
	}
	m1 := s.as("member1")
	share := func(ids []string, user string, lvl apiv1.AccessLevel) error {
		for _, id := range ids {
			if _, err := m1.fleet.ShareRobot(ctx, connect.NewRequest(&apiv1.ShareRobotRequest{RobotId: id, Username: user, Level: lvl})); err != nil {
				return fmt.Errorf("share %s with %s: %w", id, user, err)
			}
		}
		return nil
	}
	if err := share(f.viewShare, "viewer1", apiv1.AccessLevel_ACCESS_LEVEL_VIEW); err != nil {
		return err
	}
	if err := share(f.driveShare, "member2", apiv1.AccessLevel_ACCESS_LEVEL_DRIVE); err != nil {
		return err
	}
	fmt.Printf("  registered %d robots (member1 %d, member2 %d; viewer1 view %d, member2 drive %d) in %s\n",
		len(f.all), len(f.m1), len(f.m2), len(f.viewShare), len(f.driveShare), time.Since(t0).Round(time.Millisecond))
	t1 := time.Now()
	for i, id := range f.all {
		sim, err := simulator.New(simulator.Config{RobotID: id, VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV,
			Home: geo.OffsetENU(home, float64(i%20)*15, float64(i/20)*15), Seed: uint64(i + 1)})
		if err != nil {
			return err
		}
		a := agent.New(agent.Config{RobotID: id, NATSURL: *natsURL, NATSUser: "orgcs-svc", NATSPassword: *natsPass}, log, sim)
		go func() { _ = a.Run(ctx) }()
	}
	for {
		on, err := s.onlineStress(ctx)
		if err == nil && on == len(f.all) {
			fmt.Printf("  %d/%d robots ONLINE after %s (state 10 Hz each = %d msg/s)\n", on, len(f.all),
				time.Since(t1).Round(time.Millisecond), len(f.all)*10)
			return nil
		}
		if time.Since(t1) > 60*time.Second {
			return fmt.Errorf("only %d/%d robots ONLINE after 60s", on, len(f.all))
		}
		time.Sleep(time.Second)
	}
}

// onlineStress counts ONLINE stress robots from the admin's view (all of them).
func (s *stack) onlineStress(ctx context.Context) (int, error) {
	r, err := s.as("admin").fleet.ListRobots(ctx, connect.NewRequest(&apiv1.ListRobotsRequest{Site: "stress"}))
	if err != nil {
		return 0, err
	}
	on := 0
	for _, x := range r.Msg.GetRobots() {
		if x.GetConnectivity() == apiv1.Connectivity_CONNECTIVITY_ONLINE {
			on++
		}
	}
	return on, nil
}

// ---------------------------------------------------------------- streams --

func (s *stack) streams(ctx context.Context, ids []string) error {
	viewer := s.as("viewer1")
	sctx, cancel := context.WithTimeout(ctx, *duration)
	defer cancel()
	var msgs, fleetMsgs, broken atomic.Int64
	var maxAge atomic.Int64
	ages := newLat()
	var wg sync.WaitGroup
	for i := 0; i < *nStreams; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			st, err := viewer.tel.WatchTelemetry(sctx, connect.NewRequest(&apiv1.WatchTelemetryRequest{MaxRateHz: 2}))
			if err != nil {
				broken.Add(1)
				return
			}
			for st.Receive() {
				if u := st.Msg().GetState(); u != nil {
					msgs.Add(1)
					a := u.GetAgeMs()
					ages.add(time.Duration(a)*time.Millisecond, nil)
					for {
						m := maxAge.Load()
						if a <= m || maxAge.CompareAndSwap(m, a) {
							break
						}
					}
				}
			}
			if sctx.Err() == nil {
				broken.Add(1)
			}
		}()
		go func() {
			defer wg.Done()
			st, err := viewer.fleet.WatchFleet(sctx, connect.NewRequest(&apiv1.WatchFleetRequest{}))
			if err != nil {
				broken.Add(1)
				return
			}
			for st.Receive() {
				fleetMsgs.Add(1)
			}
			if sctx.Err() == nil {
				broken.Add(1)
			}
		}()
	}
	wg.Wait()
	secs := duration.Seconds()
	rate := float64(msgs.Load()) / secs / float64(*nStreams)
	fmt.Printf("  %d telemetry streams + %d fleet streams for %s\n", *nStreams, *nStreams, *duration)
	fmt.Printf("  telemetry: %d updates total, %.0f/s per stream (expected ~%d robots x 2 Hz = %d/s)\n",
		msgs.Load(), rate, len(ids)+5, 2*(len(ids)+5))
	fmt.Printf("  fleet: %d events, broken streams: %d\n", fleetMsgs.Load(), broken.Load())
	ages.report("state age at server send")
	if broken.Load() > 0 {
		return fmt.Errorf("%d streams ended early (server cut slow consumer or error)", broken.Load())
	}
	if rate < float64(len(ids))*2*0.8 {
		return fmt.Errorf("per-stream rate %.0f/s below 80%% of expected", rate)
	}
	return nil
}

// -------------------------------------------------------------------- api --

func (s *stack) api(ctx context.Context, ids []string) error {
	op := s.as("member1")
	actx, cancel := context.WithTimeout(ctx, *duration)
	defer cancel()
	stats := map[string]*lat{"ListRobots": newLat(), "GetLatestStates": newLat(), "GetStateHistory": newLat(),
		"ListMissions": newLat(), "GetLease": newLat(), "ListCommands": newLat()}
	var wg sync.WaitGroup
	var calls atomic.Int64
	for w := 0; w < *workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; actx.Err() == nil; i++ {
				id := ids[(w*7+i)%len(ids)]
				t := time.Now()
				var err error
				name := ""
				switch i % 6 {
				case 0:
					name = "ListRobots"
					_, err = op.fleet.ListRobots(actx, connect.NewRequest(&apiv1.ListRobotsRequest{}))
				case 1:
					name = "GetLatestStates"
					_, err = op.tel.GetLatestStates(actx, connect.NewRequest(&apiv1.GetLatestStatesRequest{}))
				case 2:
					name = "GetStateHistory"
					_, err = op.tel.GetStateHistory(actx, connect.NewRequest(&apiv1.GetStateHistoryRequest{RobotId: id, MaxPoints: 600,
						Start: ts(time.Now().Add(-10 * time.Minute)), End: ts(time.Now())}))
				case 3:
					name = "ListMissions"
					_, err = op.mis.ListMissions(actx, connect.NewRequest(&apiv1.ListMissionsRequest{RobotId: id, PageSize: 20}))
				case 4:
					name = "GetLease"
					_, err = op.ctl.GetLease(actx, connect.NewRequest(&apiv1.GetLeaseRequest{RobotId: id}))
				case 5:
					name = "ListCommands"
					_, err = op.ctl.ListCommands(actx, connect.NewRequest(&apiv1.ListCommandsRequest{RobotId: id, Limit: 20}))
				}
				if actx.Err() != nil {
					return
				}
				calls.Add(1)
				stats[name].add(time.Since(t), err)
			}
		}(w)
	}
	wg.Wait()
	fmt.Printf("  %d workers, %d calls in %s = %.0f req/s\n", *workers, calls.Load(), *duration, float64(calls.Load())/duration.Seconds())
	var worst time.Duration
	limited, other := 0, 0
	for _, k := range []string{"ListRobots", "GetLatestStates", "GetStateHistory", "ListMissions", "GetLease", "ListCommands"} {
		p99, _, _ := stats[k].report(k)
		if p99 > worst {
			worst = p99
		}
		for code, n := range stats[k].errs {
			if code == connect.CodeResourceExhausted.String() {
				limited += n
			} else {
				other += n
			}
		}
	}
	fmt.Printf("  rate limited: %d, other errors: %d\n", limited, other)
	if other > 0 {
		return fmt.Errorf("%d non-rate-limit errors", other)
	}
	if worst > 2*time.Second {
		return fmt.Errorf("p99 %s above 2s", worst)
	}
	return nil
}

func ts(t time.Time) *timestamppb.Timestamp { return timestamppb.New(t) }

// ------------------------------------------------------------------ lease --

func (s *stack) lease(ctx context.Context, ids []string) error {
	// Both members may drive these (member1 owns, member2 has a DRIVE share).
	ops := []*client{s.as("member1"), s.as("member2")}
	targets := ids
	type win struct {
		user, lease string
	}
	var mu sync.Mutex
	winners := map[string][]win{}
	reasons := map[string]int{}
	races := newLat()
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, id := range targets {
		for k := 0; k < 20; k++ {
			wg.Add(1)
			go func(c *client) {
				defer wg.Done()
				<-start
				t := time.Now()
				r, err := c.ctl.AcquireLease(ctx, connect.NewRequest(&apiv1.AcquireLeaseRequest{RobotId: id, TtlS: 30}))
				races.add(time.Since(t), err)
				if err != nil {
					mu.Lock()
					reasons[connect.CodeOf(err).String()+": "+errMsg(err)]++
					mu.Unlock()
				}
				if err == nil {
					mu.Lock()
					winners[id] = append(winners[id], win{c.user, r.Msg.GetLease().GetLeaseId()})
					mu.Unlock()
				}
			}(ops[k%2])
		}
	}
	close(start)
	wg.Wait()
	races.report(fmt.Sprintf("AcquireLease x%d", len(targets)*20))
	fmt.Printf("  refusals: %v\n", reasons)
	holders := map[string]win{}
	for _, id := range targets {
		users := map[string]bool{}
		leases := map[string]bool{}
		for _, w := range winners[id] {
			users[w.user] = true
			leases[w.lease] = true
		}
		// The same operator re-acquiring renews its own lease: one user, one lease id.
		if len(users) != 1 || len(leases) != 1 {
			return fmt.Errorf("robot %s: %d users / %d lease ids hold control at once", id, len(users), len(leases))
		}
		holders[id] = winners[id][0]
		g, err := s.as("member1").ctl.GetLease(ctx, connect.NewRequest(&apiv1.GetLeaseRequest{RobotId: id}))
		if err != nil || g.Msg.GetLease().GetLeaseId() != holders[id].lease {
			return fmt.Errorf("robot %s: GetLease disagrees with the winner (%v)", id, err)
		}
	}
	fmt.Printf("  %d robots x 20 concurrent acquires: exactly one holder each\n", len(targets))

	// Arm, then 20 Hz setpoints on every held robot for a few seconds.
	sp := newLat()
	var armed atomic.Int64
	sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for _, id := range targets {
		h := holders[id]
		c := s.as(h.user)
		r, err := c.ctl.IssueCommand(ctx, connect.NewRequest(&apiv1.IssueCommandRequest{RobotId: id, LeaseId: h.lease,
			Confirmed: true, Command: &apiv1.IssueCommandRequest_Arm{Arm: &urpv1.ArmCommand{}}}))
		if err == nil && r.Msg.GetCommand().GetStatus() == apiv1.CommandStatus_COMMAND_STATUS_APPLIED {
			armed.Add(1)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			tick := time.NewTicker(50 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-sctx.Done():
					return
				case <-tick.C:
					t := time.Now()
					_, err := c.ctl.SendSetpoint(sctx, connect.NewRequest(&apiv1.SendSetpointRequest{RobotId: id, LeaseId: h.lease,
						Setpoint: &urpv1.VelocitySetpoint{Frame: urpv1.Frame_FRAME_BODY_FLU, LinearMps: &urpv1.Vector3{X: 0.3},
							AngularRadps: &urpv1.Vector3{}}}))
					if sctx.Err() == nil {
						sp.add(time.Since(t), err)
					}
				}
			}
		}()
	}
	wg.Wait()
	fmt.Printf("  armed %d/%d robots\n", armed.Load(), len(targets))
	_, okN, errN := sp.report(fmt.Sprintf("SendSetpoint 20Hz x%d", len(targets)))
	// Wrong lease id on another robot must be refused (command to wrong robot).
	other := targets[1]
	if _, err := ops[0].ctl.SendSetpoint(ctx, connect.NewRequest(&apiv1.SendSetpointRequest{RobotId: other, LeaseId: holders[targets[0]].lease,
		Setpoint: &urpv1.VelocitySetpoint{Frame: urpv1.Frame_FRAME_BODY_FLU, LinearMps: &urpv1.Vector3{X: 0.1}, AngularRadps: &urpv1.Vector3{}}})); err == nil {
		return errors.New("setpoint with robot A's lease was accepted for robot B")
	}
	fmt.Println("  lease of robot A used on robot B: refused")
	for _, id := range targets {
		h := holders[id]
		c := s.as(h.user)
		_, _ = c.ctl.IssueCommand(ctx, connect.NewRequest(&apiv1.IssueCommandRequest{RobotId: id,
			Command: &apiv1.IssueCommandRequest_StopMotion{StopMotion: &urpv1.StopMotionCommand{}}}))
		_, _ = c.ctl.IssueCommand(ctx, connect.NewRequest(&apiv1.IssueCommandRequest{RobotId: id, LeaseId: h.lease,
			Command: &apiv1.IssueCommandRequest_Disarm{Disarm: &urpv1.DisarmCommand{}}}))
		_, _ = c.ctl.ReleaseLease(ctx, connect.NewRequest(&apiv1.ReleaseLeaseRequest{LeaseId: h.lease}))
	}
	if errN > okN/100 {
		return fmt.Errorf("%d of %d setpoints failed", errN, okN+errN)
	}
	return nil
}

// ---------------------------------------------------------------- mission --

func (s *stack) mission(ctx context.Context, ids []string) error {
	res, op := s.as("member1"), s.as("member1")
	robot := ids[len(ids)-1]
	st, err := op.tel.GetLatestStates(ctx, connect.NewRequest(&apiv1.GetLatestStatesRequest{RobotIds: []string{robot}}))
	if err != nil || len(st.Msg.GetStates()) == 0 {
		return fmt.Errorf("no state for %s: %v", robot, err)
	}
	p := st.Msg.GetStates()[0].GetState().GetPosition()
	plan := func(n int) *apiv1.MissionPlan {
		a := geo.OffsetENU(geo.Point{Lat: p.GetLatitudeDeg(), Lng: p.GetLongitudeDeg()}, 5+float64(n), 5)
		b := geo.OffsetENU(geo.Point{Lat: p.GetLatitudeDeg(), Lng: p.GetLongitudeDeg()}, 10, 10+float64(n))
		item := func(q geo.Point) *urpv1.MissionItem {
			return &urpv1.MissionItem{Kind: urpv1.MissionItemKind_MISSION_ITEM_KIND_WAYPOINT,
				Position: &urpv1.GeoPosition{LatitudeDeg: q.Lat, LongitudeDeg: q.Lng}}
		}
		return &apiv1.MissionPlan{Name: fmt.Sprintf("stress-%d-%d", time.Now().UnixNano(), n), RobotId: robot,
			VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV, Items: []*urpv1.MissionItem{item(a), item(b)}}
	}
	const n = 20
	type pub struct {
		id  string
		ver uint32
	}
	pubs := make([]pub, n)
	var wg sync.WaitGroup
	var perr atomic.Value
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := res.mis.CreateMission(ctx, connect.NewRequest(&apiv1.CreateMissionRequest{Plan: plan(i)}))
			if err != nil {
				perr.Store(err)
				return
			}
			v, err := res.mis.PublishMission(ctx, connect.NewRequest(&apiv1.PublishMissionRequest{MissionId: c.Msg.GetMission().GetMissionId(), ExpectedRevision: 1}))
			if err != nil {
				perr.Store(err)
				return
			}
			pubs[i] = pub{c.Msg.GetMission().GetMissionId(), v.Msg.GetVersion().GetVersion()}
		}()
	}
	wg.Wait()
	if e, _ := perr.Load().(error); e != nil {
		return fmt.Errorf("create/publish: %w", e)
	}
	// Optimistic concurrency: two editors on one revision, one must lose.
	c, _ := res.mis.CreateMission(ctx, connect.NewRequest(&apiv1.CreateMissionRequest{Plan: plan(99)}))
	mid := c.Msg.GetMission().GetMissionId()
	var aborted, updated atomic.Int64
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := res.mis.UpdateMission(ctx, connect.NewRequest(&apiv1.UpdateMissionRequest{MissionId: mid, ExpectedRevision: 1, Plan: plan(100 + i)}))
			switch connect.CodeOf(err) {
			case connect.CodeAborted:
				aborted.Add(1)
			default:
				if err == nil {
					updated.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	fmt.Printf("  10 concurrent edits of revision 1: %d won, %d got aborted\n", updated.Load(), aborted.Load())
	if updated.Load() != 1 {
		return fmt.Errorf("%d concurrent updates of the same revision succeeded (lost update)", updated.Load())
	}
	// 20 concurrent uploads of different missions to the same robot.
	ups := newLat()
	statuses := map[string]int{}
	var smu sync.Mutex
	for _, pb := range pubs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			t := time.Now()
			u, err := op.mis.UploadMission(ctx, connect.NewRequest(&apiv1.UploadMissionRequest{MissionId: pb.id, Version: pb.ver, RobotId: robot}))
			ups.add(time.Since(t), err)
			smu.Lock()
			defer smu.Unlock()
			if err != nil {
				statuses["err:"+connect.CodeOf(err).String()]++
			} else {
				statuses[u.Msg.GetUpload().GetStatus().String()]++
			}
		}()
	}
	wg.Wait()
	ups.report("UploadMission x20 same robot")
	fmt.Printf("  upload results: %v\n", statuses)
	time.Sleep(2 * time.Second)
	list, err := op.mis.ListUploads(ctx, connect.NewRequest(&apiv1.ListUploadsRequest{RobotId: robot, Limit: 100}))
	if err != nil {
		return err
	}
	final := map[string]int{}
	for _, u := range list.Msg.GetUploads() {
		final[u.GetStatus().String()]++
	}
	fmt.Printf("  final upload states on robot: %v\n", final)
	live := final["UPLOAD_STATUS_ACKNOWLEDGED"] + final["UPLOAD_STATUS_ACTIVE"] + final["UPLOAD_STATUS_PENDING"]
	if live != 1 {
		return fmt.Errorf("%d uploads are live on one robot; exactly one expected (rest superseded)", live)
	}
	// The robot's reported mission must be the live upload, not another one.
	var liveUp *apiv1.MissionUpload
	for _, u := range list.Msg.GetUploads() {
		if u.GetStatus() == apiv1.UploadStatus_UPLOAD_STATUS_ACKNOWLEDGED {
			liveUp = u
		}
	}
	st, _ = op.tel.GetLatestStates(ctx, connect.NewRequest(&apiv1.GetLatestStatesRequest{RobotIds: []string{robot}}))
	if m := st.Msg.GetStates()[0].GetState().GetMission(); liveUp != nil && m.GetChecksum() != liveUp.GetChecksum() {
		return fmt.Errorf("robot reports checksum %.8s but live upload is %.8s", m.GetChecksum(), liveUp.GetChecksum())
	}
	fmt.Println("  robot-reported mission checksum matches the live upload")

	// Duplicate MISSION_START: start twice concurrently; the robot runs it once.
	l, err := op.ctl.AcquireLease(ctx, connect.NewRequest(&apiv1.AcquireLeaseRequest{RobotId: robot, TtlS: 30}))
	if err != nil {
		return fmt.Errorf("lease: %w", err)
	}
	lid := l.Msg.GetLease().GetLeaseId()
	defer op.ctl.ReleaseLease(context.Background(), connect.NewRequest(&apiv1.ReleaseLeaseRequest{LeaseId: lid}))
	_, _ = op.ctl.IssueCommand(ctx, connect.NewRequest(&apiv1.IssueCommandRequest{RobotId: robot, LeaseId: lid, Confirmed: true,
		Command: &apiv1.IssueCommandRequest_Arm{Arm: &urpv1.ArmCommand{}}}))
	_, _ = op.ctl.IssueCommand(ctx, connect.NewRequest(&apiv1.IssueCommandRequest{RobotId: robot, LeaseId: lid, Confirmed: true,
		Command: &apiv1.IssueCommandRequest_SetOperatingMode{SetOperatingMode: &urpv1.SetOperatingModeCommand{Mode: urpv1.OperatingMode_OPERATING_MODE_MISSION}}}))
	starts := map[string]int{}
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := op.ctl.IssueCommand(ctx, connect.NewRequest(&apiv1.IssueCommandRequest{RobotId: robot, LeaseId: lid, Confirmed: true,
				Command: &apiv1.IssueCommandRequest_MissionStart{MissionStart: &urpv1.MissionStartCommand{
					MissionId: liveUp.GetMissionId(), Version: liveUp.GetVersion(), Checksum: liveUp.GetChecksum()}}}))
			smu.Lock()
			defer smu.Unlock()
			if err != nil {
				starts["err:"+connect.CodeOf(err).String()]++
				return
			}
			starts[r.Msg.GetCommand().GetStatus().String()+" "+r.Msg.GetCommand().GetMessage()]++
		}()
	}
	wg.Wait()
	fmt.Printf("  5 concurrent MISSION_START: %v\n", starts)
	applied := 0
	for k, n := range starts {
		if strings.HasPrefix(k, "COMMAND_STATUS_APPLIED") || strings.HasPrefix(k, "COMMAND_STATUS_ACCEPTED") {
			applied += n
		}
	}
	_, _ = op.ctl.IssueCommand(ctx, connect.NewRequest(&apiv1.IssueCommandRequest{RobotId: robot, LeaseId: lid,
		Command: &apiv1.IssueCommandRequest_MissionAbort{MissionAbort: &urpv1.MissionAbortCommand{}}}))
	_, _ = op.ctl.IssueCommand(ctx, connect.NewRequest(&apiv1.IssueCommandRequest{RobotId: robot, LeaseId: lid,
		Command: &apiv1.IssueCommandRequest_Disarm{Disarm: &urpv1.DisarmCommand{}}}))
	if applied != 1 {
		return fmt.Errorf("MISSION_START executed %d times; exactly once expected", applied)
	}
	return nil
}

// -------------------------------------------------------------- isolation --

func (s *stack) isolation(ctx context.Context, f *fleetPlan) error {
	ictx, cancel := context.WithTimeout(ctx, *duration/2)
	defer cancel()
	var leaks atomic.Int64
	var checks atomic.Int64
	leak := func(who, what, id string) {
		if leaks.Add(1) <= 5 {
			fmt.Printf("  LEAK: %s saw %s of %s\n", who, what, id)
		}
	}
	set := func(ids []string) map[string]bool {
		m := map[string]bool{}
		for _, id := range ids {
			m[id] = true
		}
		return m
	}
	viewerMay := set(f.viewShare)
	member2May := set(append(append([]string{}, f.m2...), f.driveShare...))
	isStress := func(id string) bool { return strings.HasPrefix(id, "stress-") }
	forbiddenFor2 := []string{}
	for _, id := range f.m1 {
		if !member2May[id] {
			forbiddenFor2 = append(forbiddenFor2, id)
		}
	}

	// Static expectations first.
	v, err := s.as("viewer1").fleet.ListRobots(ctx, connect.NewRequest(&apiv1.ListRobotsRequest{Site: "stress"}))
	if err != nil {
		return err
	}
	if got := len(v.Msg.GetRobots()); got != len(f.viewShare) {
		return fmt.Errorf("viewer1 sees %d stress robots, want exactly %d", got, len(f.viewShare))
	}
	a, err := s.as("admin").fleet.ListRobots(ctx, connect.NewRequest(&apiv1.ListRobotsRequest{Site: "stress"}))
	if err != nil {
		return err
	}
	if got := len(a.Msg.GetRobots()); got != len(f.all) {
		return fmt.Errorf("admin sees %d stress robots, want all %d", got, len(f.all))
	}
	if _, err := s.as("admin").ctl.AcquireLease(ctx, connect.NewRequest(&apiv1.AcquireLeaseRequest{RobotId: f.m1[0]})); connect.CodeOf(err) != connect.CodePermissionDenied {
		return fmt.Errorf("admin AcquireLease: %v (want permission_denied)", err)
	}
	m2 := s.as("member2")
	l, err := m2.ctl.AcquireLease(ctx, connect.NewRequest(&apiv1.AcquireLeaseRequest{RobotId: f.driveShare[0], TtlS: 10}))
	if err != nil {
		return fmt.Errorf("member2 cannot lease DRIVE-shared %s: %w", f.driveShare[0], err)
	}
	_, _ = m2.ctl.ReleaseLease(ctx, connect.NewRequest(&apiv1.ReleaseLeaseRequest{LeaseId: l.Msg.GetLease().GetLeaseId()}))
	fmt.Printf("  viewer1 sees exactly %d, admin all %d and cannot lease, member2 leased %s\n",
		len(f.viewShare), len(f.all), f.driveShare[0])

	// Then under load: member2 and viewer1 poll and stream; nothing outside
	// their share may ever show up.
	var wg sync.WaitGroup
	watch := func(who string, c *client, may map[string]bool) {
		wg.Add(2)
		go func() {
			defer wg.Done()
			st, err := c.tel.WatchTelemetry(ictx, connect.NewRequest(&apiv1.WatchTelemetryRequest{MaxRateHz: 10}))
			if err != nil {
				return
			}
			for st.Receive() {
				checks.Add(1)
				if id := st.Msg().GetState().GetRobotId(); isStress(id) && !may[id] {
					leak(who, "telemetry stream", id)
				}
			}
		}()
		go func() {
			defer wg.Done()
			st, err := c.fleet.WatchFleet(ictx, connect.NewRequest(&apiv1.WatchFleetRequest{}))
			if err != nil {
				return
			}
			for st.Receive() {
				checks.Add(1)
				if r := st.Msg().GetUpsert(); r != nil && isStress(r.GetRobotId()) && !may[r.GetRobotId()] {
					leak(who, "fleet stream", r.GetRobotId())
				}
			}
		}()
	}
	watch("member2", m2, member2May)
	watch("viewer1", s.as("viewer1"), viewerMay)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ictx.Err() == nil; i++ {
			id := forbiddenFor2[i%len(forbiddenFor2)]
			checks.Add(4)
			if r, err := m2.fleet.ListRobots(ictx, connect.NewRequest(&apiv1.ListRobotsRequest{Site: "stress"})); err == nil {
				for _, x := range r.Msg.GetRobots() {
					if !member2May[x.GetRobotId()] {
						leak("member2", "ListRobots", x.GetRobotId())
					}
				}
			}
			if r, err := m2.tel.GetLatestStates(ictx, connect.NewRequest(&apiv1.GetLatestStatesRequest{RobotIds: []string{id}})); err == nil && len(r.Msg.GetStates()) > 0 {
				leak("member2", "GetLatestStates", id)
			}
			if r, err := m2.tel.GetStateHistory(ictx, connect.NewRequest(&apiv1.GetStateHistoryRequest{RobotId: id,
				Start: ts(time.Now().Add(-5 * time.Minute)), End: ts(time.Now())})); err == nil && len(r.Msg.GetSamples()) > 0 {
				leak("member2", "GetStateHistory", id)
			}
			if _, err := m2.ctl.AcquireLease(ictx, connect.NewRequest(&apiv1.AcquireLeaseRequest{RobotId: id})); err == nil {
				leak("member2", "a control lease", id)
			}
		}
	}()
	wg.Wait()
	fmt.Printf("  %d isolation checks during load\n", checks.Load())
	if leaks.Load() > 0 {
		return fmt.Errorf("%d leaks between users", leaks.Load())
	}
	return nil
}

// ------------------------------------------------------------------ chaos --

func (s *stack) chaos(ctx context.Context, f *fleetPlan) error {
	viewer := s.as("viewer1")
	ids := f.all
	for _, svc := range []string{"nats", "telemetry", "postgres"} {
		// A stream watching the fleet across the outage, reconnecting like the UI.
		var last atomic.Int64
		sctx, cancel := context.WithCancel(ctx)
		go func() {
			for sctx.Err() == nil {
				st, err := viewer.tel.WatchTelemetry(sctx, connect.NewRequest(&apiv1.WatchTelemetryRequest{MaxRateHz: 1}))
				if err == nil {
					for st.Receive() {
						if st.Msg().GetState() != nil {
							last.Store(time.Now().UnixNano())
						}
					}
				}
				time.Sleep(500 * time.Millisecond)
			}
		}()
		time.Sleep(3 * time.Second)
		t0 := time.Now()
		cmd := exec.CommandContext(ctx, "sh", "-c", *compose+" restart "+svc)
		if outb, err := cmd.CombinedOutput(); err != nil {
			cancel()
			return fmt.Errorf("restart %s: %v %s", svc, err, outb)
		}
		restarted := time.Now()
		// Recovered = fresh telemetry flowing again AND all robots ONLINE.
		var recovered time.Duration
		for time.Since(restarted) < 90*time.Second {
			fresh := time.Since(time.Unix(0, last.Load())) < 2*time.Second && time.Unix(0, last.Load()).After(restarted)
			on, _ := s.onlineStress(ctx)
			if fresh && on == len(ids) {
				recovered = time.Since(t0)
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		cancel()
		if recovered == 0 {
			return fmt.Errorf("no recovery within 90 s after restarting %s", svc)
		}
		fmt.Printf("  restart %-9s -> live telemetry + %d robots ONLINE after %s (restart itself %s)\n",
			svc, len(ids), recovered.Round(100*time.Millisecond), restarted.Sub(t0).Round(100*time.Millisecond))
	}
	// No lease may survive as stuck after the chaos (all were released, TTL 30 s).
	time.Sleep(time.Second)
	for _, id := range f.driveShare {
		g, err := s.as("member1").ctl.GetLease(ctx, connect.NewRequest(&apiv1.GetLeaseRequest{RobotId: id}))
		if err == nil && g.Msg.GetLease() != nil {
			return fmt.Errorf("robot %s still has a lease after chaos: %v", id, g.Msg.GetLease())
		}
	}
	fmt.Println("  no stuck leases")
	return nil
}

// ---------------------------------------------------------------- cleanup --

func doCleanup() error {
	// SQL on stdin: no shell quoting of the LIKE pattern.
	cmd := exec.Command("sh", "-c", *compose+` exec -T postgres sh -c 'psql -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB"'`)
	cmd.Stdin = strings.NewReader("DELETE FROM fleet.robots WHERE robot_id LIKE 'stress-%';\n")
	out, err := cmd.CombinedOutput()
	fmt.Print(string(out))
	if err != nil {
		return err
	}
	fmt.Println("restart fleet to rebuild the registry KV:")
	out, err = exec.Command("sh", "-c", *compose+" --profile app restart fleet").CombinedOutput()
	fmt.Print(string(out))
	return err
}

// errMsg strips robot ids so identical refusals group together.
func errMsg(err error) string {
	var ce *connect.Error
	if errors.As(err, &ce) {
		m := ce.Message()
		if i := strings.Index(m, "stress-"); i >= 0 {
			m = m[:i] + "<robot>" + m[min(len(m), i+10):]
		}
		return m
	}
	return err.Error()
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(2)
	}
}
