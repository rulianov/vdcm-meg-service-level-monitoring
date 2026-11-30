package vdcm

import (
	"context"
	"fmt"
	"strings"
)

// Inventory reads the topology of the device: sources, input services,
// processing services with profiles, output services, output TSs, loop-through
// TSs, packagers with formats and decode outputs, and the relations between
// them (docs/API_SPEC.md section 7.3, docs/ARCHITECTURE.md section 5.3).
//
// Each list is fetched independently. A list that fails on its own (500, 403,
// 404, 410 or an unreadable payload) becomes a warning and its entity kinds
// are reported in Inventory.FailedKinds, so that the caller never soft-deletes
// them; it does not fail the snapshot. When a processing list fails, the
// processing services are rebuilt from ProcessingServices/BulkAlternates and
// the routings and marked Attrs["detailUnavailable"]. Only errors that mean
// the device cannot be read at all (unreachable, TLS, authentication, busy,
// cancelled context) are returned as errors.
//
// At most one InventoryOptions value is used.
func (c *Client) Inventory(ctx context.Context, opts ...InventoryOptions) (Inventory, error) {
	var o InventoryOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	dev, warns, err := c.inventoryDevice(ctx, o)
	if err != nil {
		return Inventory{}, err
	}
	managed := strings.EqualFold(firstNonEmpty(o.ComponentHandling, dev.ComponentHandling), "Managed")
	snap, err := c.fetchSnapshot(ctx, managed, o.Concurrency)
	if err != nil {
		return Inventory{}, err
	}
	inv := buildInventory(snap, dev, o)
	inv.Warnings = append(warns, inv.Warnings...)
	return inv, nil
}

// inventoryDevice returns the DeviceInfo that keys are built from: the one
// passed in the options, or one read now. A device-info call that fails on its
// own is a warning, because the inventory is still useful without interface
// addresses.
func (c *Client) inventoryDevice(ctx context.Context, o InventoryOptions) (DeviceInfo, []string, error) {
	if o.Device != nil {
		return *o.Device, nil, nil
	}
	dev, err := c.DeviceInfo(ctx)
	if err != nil {
		if !isSoftError(err) {
			return DeviceInfo{}, nil, err
		}
		return DeviceInfo{}, []string{fmt.Sprintf("device info unavailable, keys for unicast and listener endpoints are incomplete: %v", err)}, nil
	}
	return dev, dev.Warnings, nil
}
