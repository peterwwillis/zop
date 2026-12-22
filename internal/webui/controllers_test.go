package webui

import (
	"testing"

	"github.com/stretchr/testify/require"

	zopapp "github.com/peterwwillis/zop/internal/app"
)

// controllerForTest wraps an empty controller: the registry tests only care
// about identity and publication, never about a usable controller.
func controllerForTest() *userController {
	return &userController{ctrl: &zopapp.Controller{}}
}

// A registry that flipped to shutting down must refuse to publish, so nothing
// is created after the controller map was drained (ding-c79b784d).
func TestControllerRegistryRefusesPublishAfterShutdown(t *testing.T) {
	var reg controllerRegistry
	require.False(t, reg.isShuttingDown())

	reg.beginShutdown()
	require.True(t, reg.isShuttingDown())

	uc, err := reg.publish("token", controllerForTest())
	require.ErrorIs(t, err, errServerShuttingDown)
	require.Nil(t, uc, "a shutting-down registry must not return a controller")

	_, ok := reg.live("token")
	require.False(t, ok, "a refused publish must not be visible in the map")
}

// reap must only detach controllers whose session is gone; the live session's
// controller stays published and usable.
func TestControllerRegistryReapKeepsLiveControllers(t *testing.T) {
	var reg controllerRegistry
	live := controllerForTest()
	dead := controllerForTest()
	_, err := reg.publish("live", live)
	require.NoError(t, err)
	_, err = reg.publish("dead", dead)
	require.NoError(t, err)

	reaped := reg.reap(func(token string) bool { return token == "live" })

	require.Len(t, reaped, 1, "only the controller of the missing session may be detached")
	require.Same(t, dead, reaped[0], "reap must detach, not close: the caller closes it")

	got, ok := reg.live("live")
	require.True(t, ok, "a live session keeps its controller")
	require.Same(t, live, got)
	_, ok = reg.live("dead")
	require.False(t, ok, "the reaped controller must be gone from the map")
}

// Concurrent requests for one token share ONE pending build: the first caller
// leads, every other caller follows it.
func TestControllerRegistrySingleFlight(t *testing.T) {
	var reg controllerRegistry

	_, leaderBuild, leader := reg.getOrStartBuild("token")
	require.True(t, leader, "the first caller for a token leads the build")
	require.NotNil(t, leaderBuild)

	_, followerBuild, followerLeader := reg.getOrStartBuild("token")
	require.False(t, followerLeader, "a second caller must not start another build")
	require.Same(t, leaderBuild, followerBuild, "callers must share the in-flight build")

	// A build that published nothing hands its error to the followers and
	// leaves no pending entry behind.
	uc, err := reg.publish("token", controllerForTest())
	require.NoError(t, err)
	surplus := reg.endBuild("token", leaderBuild, nil, uc, nil)
	require.Nil(t, surplus, "a published controller is not surplus")
	require.NoError(t, leaderBuild.err, "a successful publish must not be reported as failed")

	got, ok := reg.live("token")
	require.True(t, ok, "the published controller must be reachable")
	require.Same(t, uc, got)
	_, pendingBuild, nextLeader := reg.getOrStartBuild("token")
	require.False(t, nextLeader, "a live controller needs no new build")
	require.Nil(t, pendingBuild)
}

// A leader that finishes without publishing must get its own controller back
// from endBuild, so it can close it instead of leaking a TTS engine and MCP
// clients; followers see the failure through the shared build.
func TestControllerRegistryEndBuildReturnsUnpublishedController(t *testing.T) {
	var reg controllerRegistry

	_, build, _ := reg.getOrStartBuild("token")

	built := &zopapp.Controller{}
	surplus := reg.endBuild("token", build, built, nil, errServerShuttingDown)

	require.Same(t, built, surplus, "an unpublished build must come back to the caller for closing")
	require.ErrorIs(t, build.err, errServerShuttingDown,
		"followers must see why nothing was published")

	_, ok := reg.live("token")
	require.False(t, ok)
}

// take detaches one controller and forgets its in-flight build (logout);
// takeAll detaches everything (config save, shutdown).
func TestControllerRegistryTake(t *testing.T) {
	var reg controllerRegistry
	uc := controllerForTest()
	_, err := reg.publish("token", uc)
	require.NoError(t, err)
	_, _, _ = reg.getOrStartBuild("other")

	require.Same(t, uc, reg.take("token"), "take returns the detached controller")
	_, ok := reg.live("token")
	require.False(t, ok, "the taken controller must be gone")

	all := reg.takeAll()
	require.Empty(t, all, "takeAll returns only the controllers still published")
	require.Empty(t, reg.controllers, "takeAll must empty the map")
}
