//go:build linux && !baremetal

package bluez

import (
	"github.com/godbus/dbus/v5"

	"tinygo.org/x/bluetooth/classic"
)

const agentPath = dbus.ObjectPath("/org/tinygo/bluetooth/agent")

// agent is a BlueZ Agent1 with no input and no output, so pairing is Just
// Works. See doc/org.bluez.Agent.rst in BlueZ.
type agent struct {
	h *Host
}

func (a agent) allow(dev dbus.ObjectPath) *dbus.Error {
	allow := a.h.pairable()
	if allow == nil {
		return nil
	}
	if addr, ok := a.h.addrOf(dev); ok && allow(addr) {
		return nil
	}
	return dbus.NewError("org.bluez.Error.Rejected", nil)
}

func (a agent) Release() *dbus.Error { return nil }

func (a agent) RequestConfirmation(dev dbus.ObjectPath, passkey uint32) *dbus.Error {
	return a.allow(dev)
}

func (a agent) RequestAuthorization(dev dbus.ObjectPath) *dbus.Error {
	return a.allow(dev)
}

func (a agent) AuthorizeService(dev dbus.ObjectPath, uuid string) *dbus.Error {
	return a.allow(dev)
}

func (a agent) Cancel() *dbus.Error { return nil }

// SetPairable makes the adapter take pairings from the devices that allow
// accepts. A nil allow accepts all. It replaces the default agent of BlueZ.
func (h *Host) SetPairable(allow func(classic.Addr) bool) error {
	h.mu.Lock()
	h.allow = allow
	exported := h.agent
	h.agent = true
	h.mu.Unlock()

	if !exported {
		err := h.bus.Export(agent{h}, agentPath, "org.bluez.Agent1")
		if err != nil {
			return err
		}
		mgr := h.bus.Object("org.bluez", "/org/bluez")
		err = mgr.Call("org.bluez.AgentManager1.RegisterAgent", 0, agentPath, "NoInputNoOutput").Err
		if err == nil {
			err = mgr.Call("org.bluez.AgentManager1.RequestDefaultAgent", 0, agentPath).Err
		}
		if err != nil {
			h.mu.Lock()
			h.agent = false
			h.mu.Unlock()
			h.bus.Export(nil, agentPath, "org.bluez.Agent1")
			return err
		}
	}
	return h.adapter.SetProperty("org.bluez.Adapter1.Pairable", dbus.MakeVariant(true))
}

func (h *Host) pairable() func(classic.Addr) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.allow
}

// addrOf reads the address of the device at path.
func (h *Host) addrOf(path dbus.ObjectPath) (classic.Addr, bool) {
	v, err := h.bus.Object("org.bluez", path).GetProperty("org.bluez.Device1.Address")
	if err != nil {
		return classic.Addr{}, false
	}
	s, _ := v.Value().(string)
	a, err := classic.ParseAddr(s)
	return a, err == nil
}
