package ports

import (
	"context"
	"fmt"
)

// maxDynamicPortReclaims bounds the new ports tried for one dynamic port
// that something else bound between being picked and the services starting.
// Losing that race once is bad luck; losing it every time means the host
// hands the same ports to something else, and more tries will not help.
const maxDynamicPortReclaims = 3

// ReclaimDynamic rechecks every port picked for this run, which was released
// after being picked and so may have been bound by something else since. A
// port that cannot be bound is replaced by another free one, with its
// variables and URLs, up to maxDynamicPortReclaims times; after that it is
// a *PortConflictError, reported like a held port without a supervisor:
// there is nothing for a supervisor to decide about a port nobody chose.
func (c *PortClaim) ReclaimDynamic(ctx context.Context, resolution *PortResolution) error {
	for _, spec := range servicePortSpecs() {
		if resolution.isHeld(spec.Name) {
			continue
		}
		for attempt := 0; ; attempt++ {
			port := HeldPort{Name: spec.Name, Service: spec.Service, Key: spec.Key, Port: *spec.field(&resolution.Ports), Origin: PortDynamic}
			failure, err := c.check(port)
			if err != nil {
				return err
			}
			if failure == nil {
				break
			}
			if attempt == maxDynamicPortReclaims {
				return &PortConflictError{Diagnosis: c.diagnose(ctx, port, failure.Err)}
			}
			picked, err := pickFreePorts(c.opener, 1, resolution.inUse())
			if err != nil {
				return fmt.Errorf("replacing the %s port: %w", spec.Name, err)
			}
			c.logger.Warn("A picked port was taken before the services started; picking another",
				"service", spec.Name, "oldPort", port.Port, "newPort", picked[0], "error", failure.Err)
			// On first boot the browser source port is picked like the
			// others but already saved, so its replacement is saved too.
			if spec.Persisted {
				if err := c.store.Save(picked[0]); err != nil {
					return fmt.Errorf("saving the browser source port: %w", err)
				}
			}
			if err := resolution.movePort(spec.Name, picked[0]); err != nil {
				return err
			}
		}
	}
	return nil
}
