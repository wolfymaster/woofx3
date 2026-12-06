package supervisor

import (
	"context"
	"net/http"
)

// updateHealth moves a running service between starting, healthy and
// unhealthy by its health check, or straight to healthy once started when it
// has none. An unhealthy service is still checked, and becomes healthy again
// when its check passes.
func (s *Supervisor) updateHealth(serviceProcess *ServiceProcess) {
	service := serviceProcess.Service
	healthURL := serviceProcess.healthURL
	if service.RunOnce {
		// A step is starting while it runs; recordExit settles its outcome.
		return
	}

	s.mu.Lock()
	process := serviceProcess.Cmd
	status := serviceProcess.Status
	lastHealth := serviceProcess.LastHealth
	s.mu.Unlock()
	if process == nil {
		return
	}

	switch {
	case status == StatusStarting && healthURL == "":
		if s.transition(serviceProcess, process, StatusStarting, StatusHealthy) {
			s.logger.Info("Service started (no health check)", "service", service.Name)
		}
	case status == StatusStarting:
		if s.checkHealth(s.ctx, healthURL) {
			if s.transition(serviceProcess, process, StatusStarting, StatusHealthy) {
				s.logger.Info("Service is healthy", "service", service.Name)
			}
		} else if s.clock.Now().Sub(lastHealth) > serviceProcess.healthTimeout {
			if s.transition(serviceProcess, process, StatusStarting, StatusUnhealthy) {
				s.logger.Warn("Service health check timeout, starting its dependents anyway", "service", service.Name, "endpoint", healthURL)
			}
		}
	case status == StatusHealthy && healthURL != "":
		if !s.checkHealth(s.ctx, healthURL) {
			if s.transition(serviceProcess, process, StatusHealthy, StatusUnhealthy) {
				s.logger.Warn("Service became unhealthy", "service", service.Name)
			}
		} else {
			s.mu.Lock()
			serviceProcess.LastHealth = s.clock.Now()
			s.mu.Unlock()
		}
	case status == StatusUnhealthy && healthURL != "":
		if s.checkHealth(s.ctx, healthURL) {
			if s.transition(serviceProcess, process, StatusUnhealthy, StatusHealthy) {
				s.logger.Info("Service is healthy", "service", service.Name)
			}
		}
	}
}

// transition moves the service from one status to another, unless its
// process has changed or its status has moved on since the caller looked: a
// health check that passes just as the process exits must not mark the
// stopped service healthy. It reports the change and, the first time every
// service is healthy, that the engine is ready.
//
// Status events about a service are emitted under s.mu, with the change they
// report, so they go out in the order the changes were made: a health check
// passing as the process exits cannot be reported after its stopped event.
// The reporter's lock is only ever taken inside s.mu, never the other way.
func (s *Supervisor) transition(serviceProcess *ServiceProcess, process serviceHandle, from ServiceStatus, to ServiceStatus) bool {
	s.mu.Lock()
	if serviceProcess.Cmd != process || serviceProcess.Status != from {
		s.mu.Unlock()
		return false
	}
	serviceProcess.Status = to
	if to == StatusHealthy {
		serviceProcess.LastHealth = s.clock.Now()
	}
	s.reporter.Service(serviceProcess.Service.Name, to.String(), process.Pid(), "")
	nowReady := s.reportReadyLocked()
	s.mu.Unlock()

	if nowReady {
		s.logger.Info("All services are healthy")
	}
	return true
}

// reportReadyLocked reports that the engine is ready, the first time every
// service counts towards it, and says whether it did.
func (s *Supervisor) reportReadyLocked() bool {
	if s.readyReported {
		return false
	}
	for _, serviceProcess := range s.services {
		if !serviceProcess.Status.countsTowardsReady() {
			return false
		}
	}
	s.readyReported = true
	s.reporter.Ready(s.childIO.Ports)
	return true
}

// checkHealthOverHTTP reports whether a GET of endpoint answers 200. A
// cancelled ctx ends the request at once.
func (s *Supervisor) checkHealthOverHTTP(ctx context.Context, endpoint string) bool {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		s.logger.Warn("Health endpoint is not a valid request", "endpoint", endpoint, "error", err)
		return false
	}
	response, err := s.httpClient.Do(request)
	if err != nil {
		return false
	}
	defer response.Body.Close()

	return response.StatusCode == http.StatusOK
}
