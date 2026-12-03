package nl

import (
	"context"
	"fmt"

	"nmb/platform"
)

// Generic netlink control family (linux/genetlink.h).
const (
	genlIDCtrl          = 0x10 // GENL_ID_CTRL
	ctrlCmdGetFamily    = 3    // CTRL_CMD_GETFAMILY
	ctrlAttrFamilyID    = 1    // CTRL_ATTR_FAMILY_ID (u16)
	ctrlAttrFamilyName  = 2    // CTRL_ATTR_FAMILY_NAME (string)
	ctrlAttrVersion     = 3    // CTRL_ATTR_VERSION (u32)
	ctrlAttrMcastGroups = 7    // CTRL_ATTR_MCAST_GROUPS (nested list)
	ctrlAttrMcastName   = 1    // CTRL_ATTR_MCAST_GRP_NAME
	ctrlAttrMcastID     = 2    // CTRL_ATTR_MCAST_GRP_ID
	// GenlHeaderLen is the size of struct genlmsghdr (cmd, version, reserved).
	GenlHeaderLen = 4
	// maxFamilyName is GENL_NAMSIZ less its NUL.
	maxFamilyName = 15
)

// Family is a generic netlink family as the kernel names it.
type Family struct {
	ID      uint16
	Name    string
	Version uint32
	Groups  map[string]uint32 // multicast group name -> id
}

// GenlHeader returns struct genlmsghdr for the command and version.
func GenlHeader(cmd, version uint8) []byte { return []byte{cmd, version, 0, 0} }

// FamilyByName asks the kernel for a generic netlink family (CTRL_CMD_GETFAMILY) on a
// NETLINK_GENERIC request socket. A family the kernel lacks (module not loaded, option not
// built) is not_found; the caller maps it to unsupported for a feature (F-04d 4.0.7).
func (c *Conn) FamilyByName(ctx context.Context, name string) (Family, error) {
	const op = "generic netlink family lookup"
	if name == "" || len(name) > maxFamilyName {
		return Family{}, &platform.Error{Op: op, Object: c.proto, Code: "invalid", Reason: "family name length"}
	}
	attrs, err := NewBuilder(c.order).Raw(GenlHeader(ctrlCmdGetFamily, 1)).String(ctrlAttrFamilyName, name).Done()
	if err != nil {
		return Family{}, &platform.Error{Op: op, Object: c.proto, Code: CodeInternal, Reason: err.Error()}
	}
	msgs, err := c.Execute(ctx, op, Message{Header: Header{Type: genlIDCtrl}, Data: attrs})
	if err != nil {
		return Family{}, err
	}
	if len(msgs) != 1 {
		return Family{}, &platform.Error{Op: op, Object: c.proto, Code: CodeLost,
			Reason: fmt.Sprintf("%d answers to one family lookup", len(msgs))}
	}
	f, err := parseFamily(c, msgs[0].Data)
	if err != nil {
		return Family{}, &platform.Error{Op: op, Object: c.proto, Code: CodeLost, Reason: clip(err.Error())}
	}
	if f.Name != name {
		return Family{}, &platform.Error{Op: op, Object: c.proto, Code: CodeLost, Reason: "the answer names another family"}
	}
	return f, nil
}

// parseFamily decodes a CTRL_CMD_NEWFAMILY payload.
func parseFamily(c *Conn, b []byte) (Family, error) {
	if len(b) < GenlHeaderLen {
		return Family{}, fmt.Errorf("%w: generic header of %d bytes", ErrMalformed, len(b))
	}
	attrs, err := ParseAttrs(c.order, b[GenlHeaderLen:])
	if err != nil {
		return Family{}, err
	}
	var f Family
	id, ok := Find(attrs, ctrlAttrFamilyID)
	if !ok {
		return Family{}, fmt.Errorf("%w: no family id", ErrMalformed)
	}
	if f.ID, err = id.Uint16(); err != nil {
		return Family{}, err
	}
	if a, ok := Find(attrs, ctrlAttrFamilyName); ok {
		f.Name = a.String()
	}
	if a, ok := Find(attrs, ctrlAttrVersion); ok {
		if f.Version, err = a.Uint32(); err != nil {
			return Family{}, err
		}
	}
	if a, ok := Find(attrs, ctrlAttrMcastGroups); ok {
		if f.Groups, err = parseGroups(a); err != nil {
			return Family{}, err
		}
	}
	return f, nil
}

// parseGroups reads the nested list of multicast groups.
func parseGroups(list Attr) (map[string]uint32, error) {
	items, err := list.Attrs()
	if err != nil {
		return nil, err
	}
	out := make(map[string]uint32, len(items))
	for _, it := range items {
		fields, err := it.Attrs()
		if err != nil {
			return nil, err
		}
		n, okN := Find(fields, ctrlAttrMcastName)
		id, okID := Find(fields, ctrlAttrMcastID)
		if !okN || !okID {
			return nil, fmt.Errorf("%w: multicast group without name or id", ErrMalformed)
		}
		v, err := id.Uint32()
		if err != nil {
			return nil, err
		}
		out[n.String()] = v
	}
	return out, nil
}
