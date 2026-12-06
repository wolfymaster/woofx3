package supervisor

import (
	"context"
	"sort"
	"time"
)

// stopGracePeriod is how long the services have, after the orchestrator is
// asked to stop, to exit on their own before whatever is left is killed. A
// host that stops the engine must allow more than this before it kills the
// container.
const stopGracePeriod = 25 * time.Second

// dependentStopPeriod is the part of stopGracePeriod the services that depend
// on others get to themselves, before the services they depend on are asked
// to stop. It must cover the workflow engine's Stop (DefaultStopDrainTimeout
// plus DefaultStopSettleTimeout in workflow/internal/engine/engine.go), which
// records through db-proxy the runs it could not finish, and the run
// recorder's drain after it (DefaultRecorderDrainTimeout in
// workflow/async_run_recorder.go). What is left of
// stopGracePeriod must cover db-proxy's final flush of module storage to its
// replica (closeTimeout in db/app/services/module_storage_service.go); a kill
// mid-flush loses the writes since the last sync. The connectors host's
// default shutdown deadline (shutdownDeadlineMs in
// connectors/src/config/host.ts) is longer than this: a connectors stop that
// drags on may find the bus and db-proxy gone.
const dependentStopPeriod = 8 * time.Second

// exitRecordPeriod bounds how long StopAll waits, once it has killed what was
// left, for the supervisor's goroutines to record and report each exit. A
// killed process exits at once unless the OS cannot reap it; the bound keeps
// such a process from holding the orchestrator open.
const exitRecordPeriod = 5 * time.Second

// StopAll stops the services in waves, in reverse dependency order, and kills
// whatever is still running once the grace period is over. It returns once
// every service's exit has been reported, so the caller's own final status
// comes after them.
//
// A service shutting down still has work to write down and announce, and it
// can do neither after the database proxy and the bus have gone, so each
// service is asked to stop only once every service that depends on it has
// exited (see stopWaves). The waves before the last share the dependent stop
// period; the last, the services everything else depends on, has what is
// left of the grace period.
//
// A run-once step is never asked to stop: cut off partway, a migration can
// leave a half-applied schema. It has until the end of the grace period to
// finish, and is killed only then.
func (s *Supervisor) StopAll() {
	deadline := s.clock.Now().Add(s.config.stopGracePeriod)
	s.mu.Lock()
	s.stopping = true
	s.stopDeadline = deadline
	s.mu.Unlock()
	s.cancel()

	waves := s.stopWaves()
	dependentsDeadline := s.clock.Now().Add(s.config.dependentStopPeriod)
	for i, wave := range waves {
		s.signalStop(wave)
		waveDeadline := dependentsDeadline
		if i == len(waves)-1 {
			waveDeadline = deadline
		}
		s.waitForExit(wave, waveDeadline)
	}
	s.waitForExit(s.serviceNames(), deadline)

	for name, serviceProcess := range s.services {
		if process := s.process(serviceProcess); process != nil {
			s.logger.Warn("Service did not exit within the grace period, killing it", "service", name)
			process.Kill()
		}
	}

	s.waitForGoroutines()
}

// stopWaves groups the services that are asked to stop, run-once steps left
// out, so that each wave holds only services whose dependents are all in
// earlier waves. A service's wave is how long the longest chain of services
// depending on it is: services nothing depends on come first, the services
// everything rests on (db-proxy, the message bus) last. A dependency on a
// run-once step does not count: a step is not running once its dependents
// have started, so it needs nothing kept up for it.
func (s *Supervisor) stopWaves() [][]string {
	dependents := make(map[string][]string)
	for name, serviceProcess := range s.services {
		if serviceProcess.Service.RunOnce {
			continue
		}
		for _, dependency := range serviceProcess.Service.Dependencies {
			dependents[dependency] = append(dependents[dependency], name)
		}
	}

	depth := make(map[string]int)
	visiting := make(map[string]bool)
	var depthOf func(name string) int
	depthOf = func(name string) int {
		if known, ok := depth[name]; ok {
			return known
		}
		if visiting[name] {
			// GetStartupOrder refuses a cycle before any service starts. Were
			// one here anyway, its members share a wave rather than the
			// shutdown failing and leaving the engine running.
			return 0
		}
		visiting[name] = true
		deepest := 0
		for _, dependent := range dependents[name] {
			deepest = max(deepest, depthOf(dependent)+1)
		}
		visiting[name] = false
		depth[name] = deepest
		return deepest
	}

	var waves [][]string
	for _, name := range s.serviceNames() {
		if s.services[name].Service.RunOnce {
			continue
		}
		wave := depthOf(name)
		for len(waves) <= wave {
			waves = append(waves, nil)
		}
		waves[wave] = append(waves[wave], name)
	}
	return waves
}

// serviceNames is every service's name, sorted.
func (s *Supervisor) serviceNames() []string {
	names := make([]string, 0, len(s.services))
	for name := range s.services {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// waitForGoroutines waits up to the exit record period for the supervisor's
// goroutines to end. It uses the wall clock rather than s.clock: what it waits
// for is the OS reaping killed processes.
func (s *Supervisor) waitForGoroutines() {
	done := make(chan struct{})
	go func() {
		s.goroutines.Wait()
		close(done)
	}()
	timer := time.NewTimer(s.config.exitRecordPeriod)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		s.logger.Warn("Services were killed but their exits were not recorded in time", "waited", s.config.exitRecordPeriod)
	}
}

// signalStop asks each named service that is running to stop.
func (s *Supervisor) signalStop(names []string) {
	for _, name := range names {
		process := s.process(s.services[name])
		if process == nil {
			continue
		}
		s.requestStop(name, process)
	}
}

// requestStop asks a service's process to stop, and kills it when it cannot
// be asked.
func (s *Supervisor) requestStop(name string, process serviceHandle) {
	s.logger.Info("Stopping service", "service", name)
	if err := process.RequestStop(); err != nil {
		s.logger.Warn("Could not ask service to stop, killing it", "service", name, "error", err)
		process.Kill()
	}
}

// stopLateStart stops a process that was started while StopAll was already
// under way, as StopAll does: a stop request (none to a run-once step), then a
// kill at the deadline. The
// phase of StopAll that would have signalled it may have looked before it
// existed, so it cannot be left to StopAll.
func (s *Supervisor) stopLateStart(serviceProcess *ServiceProcess, process serviceHandle, deadline time.Time) {
	name := serviceProcess.Service.Name
	if !serviceProcess.Service.RunOnce {
		s.requestStop(name, process)
	}
	running := func() bool { return s.process(serviceProcess) == process }
	for running() && s.clock.Now().Before(deadline) {
		s.clock.Sleep(context.Background(), s.config.stopPollInterval)
	}
	if running() {
		s.logger.Warn("Service did not exit within the grace period, killing it", "service", name)
		process.Kill()
	}
}

// waitForExit returns once none of the named services is running, or at the
// deadline.
func (s *Supervisor) waitForExit(names []string, deadline time.Time) {
	// s.ctx is already cancelled while stopping.
	for s.anyRunning(names) && s.clock.Now().Before(deadline) {
		s.clock.Sleep(context.Background(), s.config.stopPollInterval)
	}
}

func (s *Supervisor) anyRunning(names []string) bool {
	for _, name := range names {
		if s.process(s.services[name]) != nil {
			return true
		}
	}
	return false
}
