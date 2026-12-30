package monitor

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Pure-Go SNMPv1/v2c client (ASN.1 BER over UDP) with zero external dependencies.
// shortcut: SNMPv1/v2c only (community encrypted at rest); add SNMPv3 USM if needed on untrusted networks.

const (
	berTagInt          byte = 0x02
	berTagOctetStr     byte = 0x04
	berTagNull         byte = 0x05
	berTagOID          byte = 0x06
	berTagSequence     byte = 0x30
	berTagCounter32    byte = 0x41
	berTagGauge32      byte = 0x42
	berTagTimeTicks    byte = 0x43
	berTagCounter64    byte = 0x46
	berTagNoSuchObj    byte = 0x80
	berTagNoSuchInst   byte = 0x81
	berTagEndOfMibView byte = 0x82
	berTagGetReq       byte = 0xA0
	berTagGetNextReq   byte = 0xA1
	berTagGetResp      byte = 0xA2
)

type snmpVarBind struct {
	OID   string
	Tag   byte
	Int   int64
	Uint  uint64
	Bytes []byte
	OIDv  string
}

func (v snmpVarBind) isMissing() bool {
	return v.Tag == berTagNull || v.Tag == berTagNoSuchObj || v.Tag == berTagNoSuchInst || v.Tag == berTagEndOfMibView
}

func (v snmpVarBind) uintVal() (uint64, bool) {
	switch v.Tag {
	case berTagCounter32, berTagGauge32, berTagTimeTicks, berTagCounter64:
		return v.Uint, true
	case berTagInt:
		if v.Int >= 0 {
			return uint64(v.Int), true
		}
	}
	return 0, false
}

func (v snmpVarBind) floatVal() (float64, bool) {
	if u, ok := v.uintVal(); ok {
		return float64(u), true
	}
	if v.Tag == berTagOctetStr {
		if f, err := strconv.ParseFloat(strings.TrimSpace(string(v.Bytes)), 64); err == nil {
			return f, true
		}
	}
	return 0, false
}

// --- Minimal ASN.1 BER encoder/decoder ---

func berLen(n int) []byte {
	if n < 0x80 {
		return []byte{byte(n)}
	}
	var tmp [4]byte
	i := 4
	for v := n; v > 0; v >>= 8 {
		i--
		tmp[i] = byte(v & 0xff)
	}
	return append([]byte{0x80 | byte(4-i)}, tmp[i:]...)
}

func berWrap(tag byte, payload []byte) []byte {
	l := berLen(len(payload))
	out := make([]byte, 0, 1+len(l)+len(payload))
	out = append(out, tag)
	out = append(out, l...)
	out = append(out, payload...)
	return out
}

func berEncodeInt(v int64) []byte {
	var buf [9]byte
	i := 9
	for {
		i--
		buf[i] = byte(v & 0xff)
		v >>= 8
		if (v == 0 && buf[i]&0x80 == 0) || (v == -1 && buf[i]&0x80 != 0) {
			break
		}
	}
	return berWrap(berTagInt, buf[i:])
}

func berEncodeUint(tag byte, v uint64) []byte {
	var buf [9]byte
	i := 9
	for {
		i--
		buf[i] = byte(v & 0xff)
		v >>= 8
		if v == 0 {
			break
		}
	}
	if buf[i]&0x80 != 0 {
		i--
		buf[i] = 0
	}
	return berWrap(tag, buf[i:])
}

func berEncodeOID(oid string) ([]byte, error) {
	parts := strings.Split(strings.TrimPrefix(oid, "."), ".")
	if len(parts) < 2 {
		return nil, fmt.Errorf("invalid oid %q", oid)
	}
	nums := make([]uint64, len(parts))
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid oid %q: %w", oid, err)
		}
		nums[i] = n
	}
	body := []byte{byte(nums[0]*40 + nums[1])}
	for _, n := range nums[2:] {
		if n == 0 {
			body = append(body, 0)
			continue
		}
		var tmp [10]byte
		idx := len(tmp)
		for n > 0 {
			idx--
			tmp[idx] = byte(n & 0x7f)
			n >>= 7
		}
		for j := idx; j < len(tmp)-1; j++ {
			tmp[j] |= 0x80
		}
		body = append(body, tmp[idx:]...)
	}
	return berWrap(berTagOID, body), nil
}

func berReadTLV(data []byte) (tag byte, val, rest []byte, err error) {
	if len(data) < 2 {
		return 0, nil, nil, errors.New("ber: truncated tlv")
	}
	tag = data[0]
	l := int(data[1])
	pos := 2
	if l&0x80 != 0 {
		nBytes := l & 0x7f
		if nBytes == 0 || nBytes > 4 || len(data) < pos+nBytes {
			return 0, nil, nil, errors.New("ber: invalid length")
		}
		l = 0
		for i := 0; i < nBytes; i++ {
			l = (l << 8) | int(data[pos+i])
		}
		pos += nBytes
	}
	if len(data) < pos+l {
		return 0, nil, nil, errors.New("ber: value truncated")
	}
	return tag, data[pos : pos+l], data[pos+l:], nil
}

func berDecodeInt(b []byte) int64 {
	if len(b) == 0 {
		return 0
	}
	var v int64
	if b[0]&0x80 != 0 {
		v = -1
	}
	for _, c := range b {
		v = (v << 8) | int64(c)
	}
	return v
}

func berDecodeUint(b []byte) uint64 {
	var v uint64
	for _, c := range b {
		v = (v << 8) | uint64(c)
	}
	return v
}

func berDecodeOID(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	var sb strings.Builder
	first := int(b[0])
	sb.WriteString(strconv.Itoa(first / 40))
	sb.WriteByte('.')
	sb.WriteString(strconv.Itoa(first % 40))
	var sub uint64
	for _, c := range b[1:] {
		sub = (sub << 7) | uint64(c&0x7f)
		if c&0x80 == 0 {
			sb.WriteByte('.')
			sb.WriteString(strconv.FormatUint(sub, 10))
			sub = 0
		}
	}
	return sb.String()
}

// BuildSNMPPacket encodes an SNMPv1/v2c Get/GetNext/GetResponse packet.
func buildSNMPPacket(version int64, community string, pduTag byte, reqID, errStatus, errIndex int64, vbs []snmpVarBind) ([]byte, error) {
	var vbBytes []byte
	for _, vb := range vbs {
		oidEnc, err := berEncodeOID(vb.OID)
		if err != nil {
			return nil, err
		}
		var valEnc []byte
		switch vb.Tag {
		case 0, berTagNull:
			valEnc = []byte{berTagNull, 0x00}
		case berTagInt:
			valEnc = berEncodeInt(vb.Int)
		case berTagOctetStr:
			valEnc = berWrap(berTagOctetStr, vb.Bytes)
		case berTagOID:
			valEnc, err = berEncodeOID(vb.OIDv)
			if err != nil {
				return nil, err
			}
		case berTagCounter32, berTagGauge32, berTagTimeTicks, berTagCounter64:
			valEnc = berEncodeUint(vb.Tag, vb.Uint)
		case berTagNoSuchObj, berTagNoSuchInst, berTagEndOfMibView:
			valEnc = []byte{vb.Tag, 0x00}
		default:
			valEnc = []byte{berTagNull, 0x00}
		}
		vbBytes = append(vbBytes, berWrap(berTagSequence, append(oidEnc, valEnc...))...)
	}
	pduBody := append(berEncodeInt(reqID), berEncodeInt(errStatus)...)
	pduBody = append(pduBody, berEncodeInt(errIndex)...)
	pduBody = append(pduBody, berWrap(berTagSequence, vbBytes)...)

	msgBody := append(berEncodeInt(version), berWrap(berTagOctetStr, []byte(community))...)
	msgBody = append(msgBody, berWrap(pduTag, pduBody)...)
	return berWrap(berTagSequence, msgBody), nil
}

type snmpPacket struct {
	Version   int64
	Community string
	PDUTag    byte
	ReqID     int64
	ErrStatus int64
	ErrIndex  int64
	VarBinds  []snmpVarBind
}

func parseSNMPPacket(data []byte) (*snmpPacket, error) {
	tag, seq, _, err := berReadTLV(data)
	if err != nil || tag != berTagSequence {
		return nil, errors.New("snmp: invalid message sequence")
	}
	tag, verB, rest, err := berReadTLV(seq)
	if err != nil || tag != berTagInt {
		return nil, errors.New("snmp: invalid version")
	}
	tag, commB, rest, err := berReadTLV(rest)
	if err != nil || tag != berTagOctetStr {
		return nil, errors.New("snmp: invalid community")
	}
	pduTag, pduBody, _, err := berReadTLV(rest)
	if err != nil {
		return nil, errors.New("snmp: invalid pdu")
	}
	tag, reqB, pduRest, err := berReadTLV(pduBody)
	if err != nil || tag != berTagInt {
		return nil, errors.New("snmp: invalid request id")
	}
	tag, errSB, pduRest, err := berReadTLV(pduRest)
	if err != nil || tag != berTagInt {
		return nil, errors.New("snmp: invalid error status")
	}
	tag, errIB, pduRest, err := berReadTLV(pduRest)
	if err != nil || tag != berTagInt {
		return nil, errors.New("snmp: invalid error index")
	}
	tag, vbList, _, err := berReadTLV(pduRest)
	if err != nil || tag != berTagSequence {
		return nil, errors.New("snmp: invalid varbind list")
	}
	p := &snmpPacket{
		Version:   berDecodeInt(verB),
		Community: string(commB),
		PDUTag:    pduTag,
		ReqID:     berDecodeInt(reqB),
		ErrStatus: berDecodeInt(errSB),
		ErrIndex:  berDecodeInt(errIB),
	}
	for len(vbList) > 0 {
		t, vbBody, next, err := berReadTLV(vbList)
		if err != nil || t != berTagSequence {
			return nil, errors.New("snmp: invalid varbind")
		}
		vbList = next
		ot, oidB, vbRest, err := berReadTLV(vbBody)
		if err != nil || ot != berTagOID {
			return nil, errors.New("snmp: invalid varbind oid")
		}
		vt, valB, _, err := berReadTLV(vbRest)
		if err != nil {
			return nil, errors.New("snmp: invalid varbind value")
		}
		vb := snmpVarBind{OID: berDecodeOID(oidB), Tag: vt}
		switch vt {
		case berTagInt:
			vb.Int = berDecodeInt(valB)
		case berTagCounter32, berTagGauge32, berTagTimeTicks, berTagCounter64:
			vb.Uint = berDecodeUint(valB)
		case berTagOctetStr:
			vb.Bytes = append([]byte(nil), valB...)
		case berTagOID:
			vb.OIDv = berDecodeOID(valB)
		}
		p.VarBinds = append(p.VarBinds, vb)
	}
	return p, nil
}

type snmpClient struct {
	conn      net.Conn
	version   int64 // 0=v1, 1=v2c
	community string
	timeout   time.Duration
	reqID     int64
}

func dialSNMP(ctx context.Context, addr string, port int, version, community string, timeout time.Duration) (*snmpClient, error) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "udp", net.JoinHostPort(addr, strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	var seed [4]byte
	_, _ = rand.Read(seed[:])
	reqID := int64(binary.BigEndian.Uint32(seed[:]) & 0x3fffffff)
	if reqID == 0 {
		reqID = 1
	}
	ver := int64(1)
	if version == "1" {
		ver = 0
	}
	return &snmpClient{conn: conn, version: ver, community: community, timeout: timeout, reqID: reqID}, nil
}

func (c *snmpClient) Close() error { return c.conn.Close() }

func (c *snmpClient) exchange(ctx context.Context, pduTag byte, oids []string) (*snmpPacket, error) {
	vbs := make([]snmpVarBind, len(oids))
	for i, o := range oids {
		vbs[i] = snmpVarBind{OID: o, Tag: berTagNull}
	}
	c.reqID++
	reqID := c.reqID
	pkt, err := buildSNMPPacket(c.version, c.community, pduTag, reqID, 0, 0, vbs)
	if err != nil {
		return nil, err
	}

	var lastErr error
	buf := make([]byte, 65535)
	for attempt := 0; attempt < 2; attempt++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		deadline := time.Now().Add(c.timeout)
		if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
			deadline = d
		}
		_ = c.conn.SetDeadline(deadline)
		if _, err := c.conn.Write(pkt); err != nil {
			lastErr = err
			continue
		}
		n, err := c.conn.Read(buf)
		if err != nil {
			lastErr = err
			continue
		}
		resp, err := parseSNMPPacket(buf[:n])
		if err != nil {
			lastErr = err
			continue
		}
		if resp.PDUTag != berTagGetResp || resp.ReqID != reqID {
			lastErr = errors.New("snmp: unexpected response")
			continue
		}
		return resp, nil
	}
	return nil, fmt.Errorf("snmp timeout/error: %w", lastErr)
}

func (c *snmpClient) Get(ctx context.Context, oids ...string) (map[string]snmpVarBind, error) {
	resp, err := c.exchange(ctx, berTagGetReq, oids)
	if err != nil {
		return nil, err
	}
	out := make(map[string]snmpVarBind, len(resp.VarBinds))
	// In SNMPv1, if one OID in a batch doesn't exist (errStatus=2 noSuchName), query individually.
	if resp.ErrStatus != 0 && len(oids) > 1 {
		for _, o := range oids {
			single, err := c.exchange(ctx, berTagGetReq, []string{o})
			if err == nil && single.ErrStatus == 0 && len(single.VarBinds) == 1 && !single.VarBinds[0].isMissing() {
				out[single.VarBinds[0].OID] = single.VarBinds[0]
			}
		}
		return out, nil
	}
	if resp.ErrStatus != 0 {
		return out, nil
	}
	for _, vb := range resp.VarBinds {
		if !vb.isMissing() {
			out[vb.OID] = vb
		}
	}
	return out, nil
}

func (c *snmpClient) Walk(ctx context.Context, baseOID string, maxItems int) ([]snmpVarBind, error) {
	if maxItems <= 0 {
		maxItems = 256
	}
	prefix := strings.TrimPrefix(baseOID, ".") + "."
	cur := strings.TrimPrefix(baseOID, ".")
	var out []snmpVarBind
	for i := 0; i < maxItems; i++ {
		resp, err := c.exchange(ctx, berTagGetNextReq, []string{cur})
		if err != nil {
			if len(out) > 0 {
				return out, nil
			}
			return nil, err
		}
		if resp.ErrStatus != 0 || len(resp.VarBinds) == 0 {
			break
		}
		vb := resp.VarBinds[0]
		if vb.isMissing() || !strings.HasPrefix(vb.OID, prefix) || vb.OID == cur {
			break
		}
		out = append(out, vb)
		cur = vb.OID
	}
	return out, nil
}

// Standard MIB OIDs supported by NAS devices (Synology, QNAP, TrueNAS, OMV), Linux net-snmp, routers & switches.
const (
	oidSysDescr        = "1.3.6.1.2.1.1.1.0"
	oidSysUpTime       = "1.3.6.1.2.1.1.3.0"
	oidSysName         = "1.3.6.1.2.1.1.5.0"
	oidHrProcessorLoad = "1.3.6.1.2.1.25.3.3.1.2"
	oidHrStorageType   = "1.3.6.1.2.1.25.2.3.1.2"
	oidHrStorageDescr  = "1.3.6.1.2.1.25.2.3.1.3"
	oidHrStorageUnits  = "1.3.6.1.2.1.25.2.3.1.4"
	oidHrStorageSize   = "1.3.6.1.2.1.25.2.3.1.5"
	oidHrStorageUsed   = "1.3.6.1.2.1.25.2.3.1.6"
	oidHrStorageRAM    = "1.3.6.1.2.1.25.2.1.2"
	oidHrStorageDisk   = "1.3.6.1.2.1.25.2.1.4"
	oidUcdLoad1        = "1.3.6.1.4.1.2021.10.1.3.1"
	oidUcdCPUIdle      = "1.3.6.1.4.1.2021.11.11.0"
	oidUcdMemTotal     = "1.3.6.1.4.1.2021.4.5.0"
	oidUcdMemAvail     = "1.3.6.1.4.1.2021.4.6.0"
	oidUcdMemBuffer    = "1.3.6.1.4.1.2021.4.14.0"
	oidUcdMemCached    = "1.3.6.1.4.1.2021.4.15.0"
	oidIfType          = "1.3.6.1.2.1.2.2.1.3"
	oidIfInOctets      = "1.3.6.1.2.1.2.2.1.10"
	oidIfOutOctets     = "1.3.6.1.2.1.2.2.1.16"
	oidIfHCInOctets    = "1.3.6.1.2.1.31.1.1.1.6"
	oidIfHCOutOctets   = "1.3.6.1.2.1.31.1.1.1.10"
)

func oidIndex(oid, base string) string {
	return strings.TrimPrefix(oid, base+".")
}

func collectSNMP(ctx context.Context, addr string, port int, cfg SNMPTargetConfig, community string, prev *Sample, now time.Time) (*Snapshot, error) {
	c, err := dialSNMP(ctx, addr, port, cfg.Version, community, time.Duration(cfg.TimeoutSec)*time.Second)
	if err != nil {
		return nil, err
	}
	defer c.Close()

	// 1. System scalars + UCD-SNMP scalars in one Get (proves reachability & community auth).
	sys, err := c.Get(ctx,
		oidSysDescr, oidSysUpTime, oidSysName,
		oidUcdLoad1, oidUcdCPUIdle,
		oidUcdMemTotal, oidUcdMemAvail, oidUcdMemBuffer, oidUcdMemCached,
	)
	if err != nil {
		return nil, err
	}
	if len(sys) == 0 {
		return nil, errors.New("snmp: no response values (check community string or SNMP version)")
	}

	snap := &Snapshot{CollectedAt: now, Reachable: true}
	if vb, ok := sys[oidSysName]; ok {
		snap.SysName = strings.TrimSpace(string(vb.Bytes))
	}
	if vb, ok := sys[oidSysDescr]; ok {
		snap.SysDescr = strings.TrimSpace(string(vb.Bytes))
	}
	if vb, ok := sys[oidSysUpTime]; ok {
		if ticks, ok := vb.uintVal(); ok {
			sec := int64(ticks / 100) // TimeTicks = hundredths of a second
			snap.UptimeSec = &sec
		}
	}
	if vb, ok := sys[oidUcdLoad1]; ok {
		if f, ok := vb.floatVal(); ok {
			f = round2(f)
			snap.Load1 = &f
		}
	}

	// 2. CPU from HOST-RESOURCES-MIB hrProcessorLoad (average across cores), fallback to UCD ssCpuIdle.
	if cpus, err := c.Walk(ctx, oidHrProcessorLoad, 128); err == nil && len(cpus) > 0 {
		var sum float64
		var cnt int
		for _, vb := range cpus {
			if u, ok := vb.uintVal(); ok {
				sum += float64(u)
				cnt++
			}
		}
		if cnt > 0 {
			pct := clampPct(sum / float64(cnt))
			snap.CPUPct = &pct
		}
	}
	if snap.CPUPct == nil {
		if vb, ok := sys[oidUcdCPUIdle]; ok {
			if idle, ok := vb.floatVal(); ok {
				pct := clampPct(100.0 - idle)
				snap.CPUPct = &pct
			}
		}
	}

	// 3. Memory & Disks from HOST-RESOURCES-MIB hrStorageTable.
	type storageRow struct {
		typ   string
		descr string
		units int64
		size  int64
		used  int64
	}
	stor := make(map[string]*storageRow)
	getRow := func(idx string) *storageRow {
		r, ok := stor[idx]
		if !ok {
			r = &storageRow{}
			stor[idx] = r
		}
		return r
	}
	if rows, err := c.Walk(ctx, oidHrStorageType, 128); err == nil {
		for _, vb := range rows {
			getRow(oidIndex(vb.OID, oidHrStorageType)).typ = vb.OIDv
		}
	}
	if len(stor) > 0 {
		if rows, err := c.Walk(ctx, oidHrStorageDescr, 128); err == nil {
			for _, vb := range rows {
				getRow(oidIndex(vb.OID, oidHrStorageDescr)).descr = strings.TrimSpace(string(vb.Bytes))
			}
		}
		if rows, err := c.Walk(ctx, oidHrStorageUnits, 128); err == nil {
			for _, vb := range rows {
				if u, ok := vb.uintVal(); ok {
					getRow(oidIndex(vb.OID, oidHrStorageUnits)).units = int64(u)
				}
			}
		}
		if rows, err := c.Walk(ctx, oidHrStorageSize, 128); err == nil {
			for _, vb := range rows {
				if u, ok := vb.uintVal(); ok {
					getRow(oidIndex(vb.OID, oidHrStorageSize)).size = int64(u)
				}
			}
		}
		if rows, err := c.Walk(ctx, oidHrStorageUsed, 128); err == nil {
			for _, vb := range rows {
				if u, ok := vb.uintVal(); ok {
					getRow(oidIndex(vb.OID, oidHrStorageUsed)).used = int64(u)
				}
			}
		}
	}
	keys := make([]string, 0, len(stor))
	for k := range stor {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		r := stor[k]
		if r.units <= 0 || r.size <= 0 {
			continue
		}
		total := r.size * r.units
		used := r.used * r.units
		if used < 0 {
			used = 0
		}
		pct := clampPct(100.0 * float64(used) / float64(total))
		switch r.typ {
		case oidHrStorageRAM:
			if snap.MemTotalBytes == nil || total > *snap.MemTotalBytes {
				t, u, p := total, used, pct
				snap.MemTotalBytes = &t
				snap.MemUsedBytes = &u
				snap.MemPct = &p
			}
		case oidHrStorageDisk:
			if strings.HasPrefix(r.descr, "/dev") || strings.HasPrefix(r.descr, "/run") || strings.HasPrefix(r.descr, "/sys") {
				continue
			}
			snap.Filesystems = append(snap.Filesystems, FilesystemMetric{
				Mount:      r.descr,
				UsedBytes:  used,
				TotalBytes: total,
				Pct:        pct,
			})
		}
	}
	pickPrimaryDisk(snap, cfg.DiskMount)

	// UCD-SNMP memory fallback (values in KiB).
	if snap.MemPct == nil {
		if totVB, ok := sys[oidUcdMemTotal]; ok {
			if totKB, ok := totVB.uintVal(); ok && totKB > 0 {
				var availKB uint64
				if v, ok := sys[oidUcdMemAvail]; ok {
					availKB, _ = v.uintVal()
				}
				if v, ok := sys[oidUcdMemBuffer]; ok {
					b, _ := v.uintVal()
					availKB += b
				}
				if v, ok := sys[oidUcdMemCached]; ok {
					ca, _ := v.uintVal()
					availKB += ca
				}
				if availKB > totKB {
					availKB = totKB
				}
				tot := int64(totKB * 1024)
				used := int64((totKB - availKB) * 1024)
				pct := clampPct(100.0 * float64(used) / float64(tot))
				snap.MemTotalBytes = &tot
				snap.MemUsedBytes = &used
				snap.MemPct = &pct
			}
		}
	}

	// 4. Network traffic (prefer 64-bit IF-MIB HC counters, fallback to 32-bit IF-MIB).
	loopback := make(map[string]bool)
	if types, err := c.Walk(ctx, oidIfType, 256); err == nil {
		for _, vb := range types {
			if t, ok := vb.uintVal(); ok && t == 24 { // softwareLoopback = 24
				loopback[oidIndex(vb.OID, oidIfType)] = true
			}
		}
	}
	var rxSum, txSum uint64
	var gotNet, is32 bool
	if cfg.Version != "1" {
		hcIn, _ := c.Walk(ctx, oidIfHCInOctets, 256)
		hcOut, _ := c.Walk(ctx, oidIfHCOutOctets, 256)
		if len(hcIn) > 0 || len(hcOut) > 0 {
			for _, vb := range hcIn {
				if !loopback[oidIndex(vb.OID, oidIfHCInOctets)] {
					if u, ok := vb.uintVal(); ok {
						rxSum += u
						gotNet = true
					}
				}
			}
			for _, vb := range hcOut {
				if !loopback[oidIndex(vb.OID, oidIfHCOutOctets)] {
					if u, ok := vb.uintVal(); ok {
						txSum += u
						gotNet = true
					}
				}
			}
		}
	}
	if !gotNet {
		in32, _ := c.Walk(ctx, oidIfInOctets, 256)
		out32, _ := c.Walk(ctx, oidIfOutOctets, 256)
		for _, vb := range in32 {
			if !loopback[oidIndex(vb.OID, oidIfInOctets)] {
				if u, ok := vb.uintVal(); ok {
					rxSum += u
					gotNet = true
					is32 = true
				}
			}
		}
		for _, vb := range out32 {
			if !loopback[oidIndex(vb.OID, oidIfOutOctets)] {
				if u, ok := vb.uintVal(); ok {
					txSum += u
					gotNet = true
					is32 = true
				}
			}
		}
	}
	if gotNet {
		snap.RawCounters.NetRxBytes = rxSum
		snap.RawCounters.NetTxBytes = txSum
		snap.RawCounters.Net32Bit = is32
		computeNetRates(snap, prev, now, is32)
	}

	return snap, nil
}
