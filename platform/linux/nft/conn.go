package nft

import (
	"context"
	"encoding/binary"
	"errors"
	"strings"

	"golang.org/x/sys/unix"

	"nmb/platform"
	"nmb/platform/linux/nl"
)

// Conn is the backend's request socket (NETLINK_NETFILTER, CAP_NET_ADMIN for writes).
type Conn struct {
	c   *nl.Conn
	enc enc
}

// Open opens the socket in the caller's network namespace.
func Open() (*Conn, error) {
	c, err := nl.Dial(unix.NETLINK_NETFILTER)
	if err != nil {
		return nil, err
	}
	return &Conn{c: c, enc: enc{order: binary.NativeEndian}}, nil
}

// Close closes the socket.
func (c *Conn) Close() error { return c.c.Close() }

// Pid is the socket's port id (attribution of the monitor's events, 5.3).
func (c *Conn) Pid() uint32 { return c.c.Pid() }

func refuse(op, reason string) error {
	return &platform.Error{Op: op, Object: "nf_tables", Code: "invalid", Reason: reason}
}

func (c *Conn) batch(ctx context.Context, op string, msgs []nl.Message) error {
	return c.c.Batch(ctx, op, unix.NFNL_MSG_BATCH_BEGIN, unix.NFNL_MSG_BATCH_END,
		nfgen(unix.AF_UNSPEC, unix.NFNL_SUBSYS_NFTABLES), msgs)
}

// Apply replaces every table given in one batch (N02-R05): all of them or none.
func (c *Conn) Apply(ctx context.Context, tables []Table) error {
	var msgs []nl.Message
	for _, t := range tables {
		ms, err := c.enc.tableMessages(t)
		if err != nil {
			return refuse("firewall apply", err.Error())
		}
		msgs = append(msgs, ms...)
	}
	return c.batch(ctx, "firewall apply", msgs)
}

// Remove deletes NMB's tables of these names in one batch; a table that is not there is fine.
func (c *Conn) Remove(ctx context.Context, names []string) error {
	var msgs []nl.Message
	for _, n := range names {
		if !strings.HasPrefix(n, Prefix) {
			return refuse("firewall remove", "not an NMB table: "+n)
		}
		b, err := nl.NewBuilder(c.enc.order).Raw(nfgen(unix.NFPROTO_INET, 0)).String(unix.NFTA_TABLE_NAME, n).Done()
		if err != nil {
			return err
		}
		msgs = append(msgs, nl.Message{Header: nl.Header{Type: msgType(unix.NFT_MSG_NEWTABLE), Flags: nl.FlagCreate}, Data: b},
			nl.Message{Header: nl.Header{Type: msgType(unix.NFT_MSG_DELTABLE)}, Data: b})
	}
	if len(msgs) == 0 {
		return nil
	}
	return c.batch(ctx, "firewall remove", msgs)
}

// Tables lists the names of the inet tables (NMB's and others', read only).
func (c *Conn) Tables(ctx context.Context) ([]string, error) {
	msgs, err := c.c.Execute(ctx, "firewall tables", nl.Message{
		Header: nl.Header{Type: msgType(unix.NFT_MSG_GETTABLE), Flags: nl.FlagDump}, Data: nfgen(unix.NFPROTO_INET, 0)})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range msgs {
		if len(m.Data) < 4 {
			continue
		}
		attrs, err := nl.ParseAttrs(c.enc.order, m.Data[4:])
		if err != nil {
			return nil, err
		}
		if a, ok := nl.Find(attrs, unix.NFTA_TABLE_NAME); ok {
			out = append(out, a.String())
		}
	}
	return out, nil
}

// Verify dumps table t and compares it with the model: diff is "" when equal, else what
// differs (a missing table: "missing").
func (c *Conn) Verify(ctx context.Context, t Table) (diff string, err error) {
	chains, err := c.dump(ctx, t.Name)
	var pe *platform.Error
	if errors.As(err, &pe) && pe.Code == nl.CodeNotFound {
		return "missing", nil
	}
	if err != nil {
		return "", err
	}
	return c.enc.compare(t, chains)
}

func (c *Conn) dump(ctx context.Context, table string) ([]dumpedChain, error) {
	req := func(typ uint16, attr uint16) nl.Message {
		b, _ := nl.NewBuilder(c.enc.order).Raw(nfgen(unix.NFPROTO_INET, 0)).String(attr, table).Done()
		return nl.Message{Header: nl.Header{Type: msgType(typ), Flags: nl.FlagDump}, Data: b}
	}
	if _, err := c.c.Execute(ctx, "firewall table get", nl.Message{Header: nl.Header{Type: msgType(unix.NFT_MSG_GETTABLE)},
		Data: req(unix.NFT_MSG_GETTABLE, unix.NFTA_TABLE_NAME).Data}); err != nil {
		return nil, err
	}
	cm, err := c.c.Execute(ctx, "firewall chain dump", req(unix.NFT_MSG_GETCHAIN, unix.NFTA_CHAIN_TABLE))
	if err != nil {
		return nil, err
	}
	var chains []dumpedChain
	for _, m := range cm {
		d, err := decodeChain(c.enc.order, m)
		if err != nil {
			return nil, err
		}
		if d.table == table {
			chains = append(chains, d)
		}
	}
	rm, err := c.c.Execute(ctx, "firewall rule dump", req(unix.NFT_MSG_GETRULE, unix.NFTA_RULE_TABLE))
	if err != nil {
		return nil, err
	}
	for _, m := range rm {
		tab, name, ex, err := decodeRule(c.enc.order, m)
		if err != nil {
			return nil, err
		}
		for i := range chains {
			if tab == table && chains[i].name == name {
				chains[i].rules = append(chains[i].rules, ex)
			}
		}
	}
	return chains, nil
}
