package rdpdr

import (
	"bytes"
	"context"
	"encoding/binary"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type capture struct{ packets [][]byte }

func (c *capture) SendToChannel(channel string, s []byte) (int, error) {
	if channel != "rdpdr" {
		panic("unexpected channel " + channel)
	}
	c.packets = append(c.packets, bytes.Clone(s))
	return len(s), nil
}

func (c *capture) take(t *testing.T) []byte {
	t.Helper()
	if len(c.packets) == 0 {
		t.Fatal("expected a packet, got none")
	}
	p := c.packets[0]
	c.packets = c.packets[1:]
	return p
}

func newTestDrive(t *testing.T) (*Drive, *capture, string) {
	t.Helper()
	dir := t.TempDir()
	d, err := NewDrive("mcp", dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	c := &capture{}
	d.Sender(c)
	return d, c, dir
}

func packet(component, id uint16, body ...[]byte) []byte {
	w := header(component, id)
	for _, b := range body {
		w.bytes(b)
	}
	return w.buf
}

const accessDelete = 0x00010000

func le32(v uint32) []byte { return binary.LittleEndian.AppendUint32(nil, v) }

func TestHandshakeAnnouncesDriveAfterLogon(t *testing.T) {
	d, c, _ := newTestDrive(t)

	d.Process(packet(componentCore, packetServerAnnounce, []byte{1, 0, 0x0D, 0}, le32(7)))
	confirm := &reader{buf: c.take(t)}
	if confirm.u16() != componentCore || confirm.u16() != packetClientIDConfirm {
		t.Fatal("first reply is not a client ID confirm")
	}
	confirm.u16()
	confirm.u16()
	if id := confirm.u32(); id != 7 {
		t.Fatalf("client id echoed as %d, want 7", id)
	}
	name := &reader{buf: c.take(t)}
	name.u16()
	if name.u16() != packetClientName {
		t.Fatal("second reply is not a client name")
	}

	d.Process(packet(componentCore, packetServerCapability, []byte{0, 0, 0, 0}))
	caps := &reader{buf: c.take(t)}
	caps.u16()
	if caps.u16() != packetClientCapability {
		t.Fatal("no client capability response")
	}

	d.Process(packet(componentCore, packetClientIDConfirm, []byte{1, 0, 0x0D, 0}, le32(7)))
	if len(c.packets) != 0 {
		t.Fatal("drive announced before user logon on a modern server")
	}

	d.Process(packet(componentCore, packetUserLoggedOn))
	ann := &reader{buf: c.take(t)}
	ann.u16()
	if ann.u16() != packetDeviceListAnnce {
		t.Fatal("no device list announce after logon")
	}
	if n := ann.u32(); n != 1 {
		t.Fatalf("announced %d devices, want 1", n)
	}
	if typ := ann.u32(); typ != deviceTypeFilesystem {
		t.Fatalf("device type %d, want filesystem", typ)
	}
	ann.u32()
	if dos := string(bytes.TrimRight(ann.take(8), "\x00")); dos != "mcp" {
		t.Fatalf("dos name %q, want mcp", dos)
	}
	fullName := ann.take(int(ann.u32()))
	if want := []byte("mcp\x00"); !bytes.Equal(fullName, want) {
		t.Fatalf("device data % x, want the null-terminated 8-bit name % x", fullName, want)
	}

	d.Process(packet(componentCore, packetUserLoggedOn))
	if len(c.packets) != 0 {
		t.Fatal("drive announced twice")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := d.WaitAccepted(ctx); err == nil {
		t.Fatal("the drive reported accepted before the server replied")
	}
	d.Process(packet(componentCore, packetDeviceReply, le32(driveDeviceID), le32(0)))
	if err := d.WaitAccepted(context.Background()); err != nil {
		t.Fatal(err)
	}

	d.Process(packet(componentCore, packetServerAnnounce, []byte{1, 0, 0x0D, 0}, le32(8)))
	ctx2, cancel2 := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel2()
	if err := d.WaitAccepted(ctx2); err == nil {
		t.Fatal("acceptance survived a new connection's server announce")
	}
}

func packetIDs(t *testing.T, c *capture) []uint16 {
	t.Helper()
	ids := make([]uint16, 0, len(c.packets))
	for range len(c.packets) {
		r := &reader{buf: c.take(t)}
		r.u16()
		ids = append(ids, r.u16())
	}
	return ids
}

func serverAnnounce(minor uint16, clientID uint32) []byte {
	return packet(componentCore, packetServerAnnounce, []byte{1, 0, byte(minor), byte(minor >> 8)}, le32(clientID))
}

func TestHandshakeAnnouncesDriveOnlyAfterCapabilityExchangeAndClientIDConfirm(t *testing.T) {
	serverCaps := packet(componentCore, packetServerCapability, []byte{0, 0, 0, 0})
	idConfirm := packet(componentCore, packetClientIDConfirm, []byte{1, 0, 0x0D, 0}, le32(7))
	loggedOn := packet(componentCore, packetUserLoggedOn)

	cases := []struct {
		name  string
		minor uint16
		order [][]byte
	}{
		{"logon before capabilities", 0x0D, [][]byte{loggedOn, serverCaps, idConfirm}},
		{"logon before client id confirm", 0x0D, [][]byte{serverCaps, loggedOn, idConfirm}},
		{"client id confirm before capabilities", 0x0D, [][]byte{idConfirm, loggedOn, serverCaps}},
		{"logon last", 0x0D, [][]byte{serverCaps, idConfirm, loggedOn}},
		{"rdp 5.1 server without logon", serverMinorAnnounceOK, [][]byte{idConfirm, serverCaps}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, c, _ := newTestDrive(t)
			d.Process(serverAnnounce(tc.minor, 7))
			if got := packetIDs(t, c); !slices.Equal(got, []uint16{packetClientIDConfirm, packetClientName}) {
				t.Fatalf("announce replies %x, want client id confirm and client name", got)
			}
			var sent []uint16
			for i, p := range tc.order {
				d.Process(p)
				ids := packetIDs(t, c)
				if i < len(tc.order)-1 && slices.Contains(ids, packetDeviceListAnnce) {
					t.Fatalf("drive announced after step %d of %d, before the handshake completed", i+1, len(tc.order))
				}
				sent = append(sent, ids...)
			}
			if !slices.Contains(sent, packetClientCapability) {
				t.Fatal("no client capability response")
			}
			if sent[len(sent)-1] != packetDeviceListAnnce {
				t.Fatalf("packets sent %x, want the device list announce last", sent)
			}
			if slices.Index(sent, packetClientCapability) > slices.Index(sent, packetDeviceListAnnce) {
				t.Fatalf("packets sent %x: drive announced before the client capabilities", sent)
			}
		})
	}
}

func TestReannouncedChannelWaitsForNewCapabilityExchange(t *testing.T) {
	d, c, _ := newTestDrive(t)
	serverCaps := packet(componentCore, packetServerCapability, []byte{0, 0, 0, 0})
	idConfirm := packet(componentCore, packetClientIDConfirm, []byte{1, 0, 0x0D, 0}, le32(7))
	loggedOn := packet(componentCore, packetUserLoggedOn)

	for _, p := range [][]byte{serverAnnounce(0x0D, 7), serverCaps, idConfirm, loggedOn} {
		d.Process(p)
	}
	if ids := packetIDs(t, c); ids[len(ids)-1] != packetDeviceListAnnce {
		t.Fatalf("first connection sent %x, want a device list announce last", ids)
	}

	d.Process(serverAnnounce(0x0D, 8))
	packetIDs(t, c)
	d.Process(loggedOn)
	if ids := packetIDs(t, c); len(ids) != 0 {
		t.Fatalf("re-announced channel sent %x on logon before its capability exchange, want nothing", ids)
	}
	d.Process(serverCaps)
	if ids := packetIDs(t, c); !slices.Equal(ids, []uint16{packetClientCapability}) {
		t.Fatalf("server capability answered with %x, want only the client capabilities", ids)
	}
	d.Process(idConfirm)
	if ids := packetIDs(t, c); !slices.Equal(ids, []uint16{packetDeviceListAnnce}) {
		t.Fatalf("client id confirm answered with %x, want the device list announce", ids)
	}
	d.Process(loggedOn)
	if ids := packetIDs(t, c); len(ids) != 0 {
		t.Fatalf("drive announced again: %x", ids)
	}
}

type ioReply struct {
	status ntStatus
	body   *reader
}

func irp(d *Drive, c *capture, t *testing.T, fileID uint32, major irpMajor, minor uint32, body []byte) ioReply {
	t.Helper()
	d.Process(packet(componentCore, packetDeviceIORequest,
		le32(driveDeviceID), le32(fileID), le32(99), le32(uint32(major)), le32(minor), body))
	r := &reader{buf: c.take(t)}
	r.u16()
	if r.u16() != packetDeviceIOResponse {
		t.Fatal("not an I/O completion")
	}
	r.u32()
	if id := r.u32(); id != 99 {
		t.Fatalf("completion id %d, want 99", id)
	}
	return ioReply{status: ntStatus(r.u32()), body: r}
}

func createBody(path string, access, disposition, options uint32) []byte {
	name := encodeUTF16(path, true)
	var w writer
	w.u32(access)
	w.u64(0)
	w.u32(0)
	w.u32(7)
	w.u32(disposition)
	w.u32(options)
	w.u32(uint32(len(name)))
	w.bytes(name)
	return w.buf
}

func open(t *testing.T, d *Drive, c *capture, path string, access, disposition, options uint32) (uint32, ntStatus) {
	t.Helper()
	rep := irp(d, c, t, 0, irpCreate, 0, createBody(path, access, disposition, options))
	return rep.body.u32(), rep.status
}

func TestCreateWriteReadRoundTrip(t *testing.T) {
	d, c, dir := newTestDrive(t)
	if err := os.Mkdir(filepath.Join(dir, "rpc"), 0o755); err != nil {
		t.Fatal(err)
	}

	id, status := open(t, d, c, `\rpc\req.json`, accessGenericWr, dispositionCreate, optionNonDirectoryFile)
	if status != statusSuccess {
		t.Fatalf("create: status 0x%08x", status)
	}

	payload := []byte(`{"hello":"world"}`)
	var w writer
	w.u32(uint32(len(payload)))
	w.u64(0)
	w.zeros(20)
	w.bytes(payload)
	rep := irp(d, c, t, id, irpWrite, 0, w.buf)
	if rep.status != statusSuccess || rep.body.u32() != uint32(len(payload)) {
		t.Fatalf("write: status 0x%08x", rep.status)
	}

	var rd writer
	rd.u32(1024)
	rd.u64(9)
	rd.zeros(20)
	rep = irp(d, c, t, id, irpRead, 0, rd.buf)
	n := rep.body.u32()
	if got := string(rep.body.take(int(n))); got != `"world"}` {
		t.Fatalf("read at offset 9 = %q", got)
	}

	var q writer
	q.u32(fileStandardInformation)
	q.u32(0)
	q.zeros(24)
	rep = irp(d, c, t, id, irpQueryInformation, 0, q.buf)
	rep.body.u32()
	rep.body.u64()
	if size := rep.body.u64(); size != uint64(len(payload)) {
		t.Fatalf("end of file %d, want %d", size, len(payload))
	}

	if rep := irp(d, c, t, id, irpClose, 0, make([]byte, 32)); rep.status != statusSuccess {
		t.Fatalf("close: status 0x%08x", rep.status)
	}
	got, err := os.ReadFile(filepath.Join(dir, "rpc", "req.json"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("file on disk = %q, %v", got, err)
	}
}

func TestCreateDispositions(t *testing.T) {
	d, c, dir := newTestDrive(t)
	if err := os.WriteFile(filepath.Join(dir, "exists"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		path        string
		disposition uint32
		want        ntStatus
	}{
		{`\exists`, dispositionCreate, statusObjectNameCollision},
		{`\missing`, dispositionOpen, statusObjectNameNotFound},
		{`\nodir\missing`, dispositionOpen, statusObjectPathNotFound},
		{`\nodir\missing`, dispositionCreate, statusObjectPathNotFound},
		{`\missing`, dispositionOverwrite, statusObjectNameNotFound},
		{`\exists`, dispositionOpen, statusSuccess},
		{`\fresh`, dispositionOpenIf, statusSuccess},
	}
	for _, tc := range cases {
		if _, got := open(t, d, c, tc.path, accessGenericWr, tc.disposition, 0); got != tc.want {
			t.Errorf("%s disposition %d: status 0x%08x, want 0x%08x", tc.path, tc.disposition, got, tc.want)
		}
	}
}

func TestPathsCannotEscapeRoot(t *testing.T) {
	d, c, dir := newTestDrive(t)
	outside := filepath.Join(filepath.Dir(dir), "escaped")
	t.Cleanup(func() { os.Remove(outside) })

	id, status := open(t, d, c, `\..\..\escaped`, accessGenericWr, dispositionCreate, 0)
	if status != statusSuccess {
		t.Fatalf("create: status 0x%08x", status)
	}
	irp(d, c, t, id, irpClose, 0, make([]byte, 32))
	if _, err := os.Stat(outside); err == nil {
		t.Fatal("a .. path wrote outside the drive root")
	}
	if _, err := os.Stat(filepath.Join(dir, "escaped")); err != nil {
		t.Fatalf("the .. path should resolve inside the root: %v", err)
	}
}

func renameBody(target string, replace bool) []byte {
	name := encodeUTF16(target, true)
	var info writer
	info.u8(map[bool]uint8{true: 1, false: 0}[replace])
	info.u8(0)
	info.u32(uint32(len(name)))
	info.bytes(name)
	var w writer
	w.u32(fileRenameInformation)
	w.u32(uint32(len(info.buf)))
	w.zeros(24)
	w.bytes(info.buf)
	return w.buf
}

func TestRenameReplacesOnlyWhenAsked(t *testing.T) {
	d, c, dir := newTestDrive(t)
	for name, body := range map[string]string{"a.tmp": "new", "a.json": "old"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	id, _ := open(t, d, c, `\a.tmp`, accessGenericWr, dispositionOpen, 0)

	if rep := irp(d, c, t, id, irpSetInformation, 0, renameBody(`\a.json`, false)); rep.status != statusObjectNameCollision {
		t.Fatalf("rename without replace: status 0x%08x", rep.status)
	}
	if rep := irp(d, c, t, id, irpSetInformation, 0, renameBody(`\a.json`, true)); rep.status != statusSuccess {
		t.Fatalf("rename with replace: status 0x%08x", rep.status)
	}
	irp(d, c, t, id, irpClose, 0, make([]byte, 32))

	got, err := os.ReadFile(filepath.Join(dir, "a.json"))
	if err != nil || string(got) != "new" {
		t.Fatalf("a.json = %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "a.tmp")); err == nil {
		t.Fatal("a.tmp still exists after rename")
	}
}

func TestDeleteOnDisposition(t *testing.T) {
	d, c, dir := newTestDrive(t)
	if err := os.WriteFile(filepath.Join(dir, "gone"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "full", "child"), 0o755); err != nil {
		t.Fatal(err)
	}
	disposition := func(pending bool) []byte {
		var w writer
		w.u32(fileDispositionInformation)
		w.u32(1)
		w.zeros(24)
		w.u8(map[bool]uint8{true: 1, false: 0}[pending])
		return w.buf
	}

	id, _ := open(t, d, c, `\gone`, accessDelete, dispositionOpen, 0)
	if rep := irp(d, c, t, id, irpSetInformation, 0, disposition(true)); rep.status != statusSuccess {
		t.Fatalf("disposition: status 0x%08x", rep.status)
	}
	irp(d, c, t, id, irpClose, 0, make([]byte, 32))
	if _, err := os.Stat(filepath.Join(dir, "gone")); err == nil {
		t.Fatal("file survived delete-on-close")
	}

	dirID, _ := open(t, d, c, `\full`, accessDelete, dispositionOpen, optionDirectoryFile)
	if rep := irp(d, c, t, dirID, irpSetInformation, 0, disposition(true)); rep.status != statusDirectoryNotEmpty {
		t.Fatalf("deleting a non-empty directory: status 0x%08x", rep.status)
	}
}

func queryDirectoryBody(class uint32, initial bool, pattern string) []byte {
	name := encodeUTF16(pattern, true)
	var w writer
	w.u32(class)
	w.u8(pick[uint8](initial, 1, 0))
	w.u32(uint32(len(name)))
	w.zeros(23)
	w.bytes(name)
	return w.buf
}

func TestQueryDirectoryPlacesTheNameWhereWindowsReadsIt(t *testing.T) {
	for _, tc := range []struct {
		class      uint32
		nameOffset int
	}{
		{fileDirectoryInformation, 64},
		{fileFullDirectoryInformation, 68},
		{fileBothDirectoryInformation, 93},
		{fileNamesInformation, 12},
	} {
		d, c, dir := newTestDrive(t)
		if err := os.WriteFile(filepath.Join(dir, "a.json"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		id, _ := open(t, d, c, `\`, 0, dispositionOpen, optionDirectoryFile)
		rep := irp(d, c, t, id, irpDirectoryControl, minorQueryDirectory, queryDirectoryBody(tc.class, true, `\*`))
		if rep.status != statusSuccess {
			t.Fatalf("class %d: status %s", tc.class, rep.status)
		}
		name := encodeUTF16("a.json", false)
		entry := rep.body.take(int(rep.body.u32()))
		if len(entry) != tc.nameOffset+len(name) || !bytes.Equal(entry[tc.nameOffset:], name) {
			t.Errorf("class %d: entry of %d bytes % x, want the name at offset %d", tc.class, len(entry), entry, tc.nameOffset)
		}
	}
}

func TestQueryDirectoryFiltersAndOrders(t *testing.T) {
	d, c, dir := newTestDrive(t)
	for _, name := range []string{"b.json", "a.json", "c.tmp"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	id, _ := open(t, d, c, `\`, 0, dispositionOpen, optionDirectoryFile)

	query := func(initial bool, pattern string) ioReply {
		return irp(d, c, t, id, irpDirectoryControl, minorQueryDirectory, queryDirectoryBody(fileNamesInformation, initial, pattern))
	}
	entryName := func(rep ioReply) string {
		rep.body.u32()
		rep.body.u32()
		rep.body.u32()
		n := rep.body.u32()
		return decodeUTF16(rep.body.take(int(n)))
	}

	var got []string
	rep := query(true, `\*.JSON`)
	for rep.status == statusSuccess {
		got = append(got, entryName(rep))
		rep = query(false, "")
	}
	if rep.status != statusNoMoreFiles {
		t.Fatalf("end of listing: status 0x%08x", rep.status)
	}
	if len(got) != 2 || got[0] != "a.json" || got[1] != "b.json" {
		t.Fatalf("listing = %v, want [a.json b.json]", got)
	}

	if rep := query(true, `\nothing*`); rep.status != statusNoSuchFile {
		t.Fatalf("empty initial query: status 0x%08x", rep.status)
	}
}

func TestWildcardMatch(t *testing.T) {
	cases := []struct {
		pattern, name string
		want          bool
	}{
		{"*", "anything", true},
		{"*.json", "a.json", true},
		{"*.json", "a.json.tmp", false},
		{"a?c", "abc", true},
		{"a?c", "ac", false},
		{"<.json", "x.JSON", true},
		{"ready", "READY", true},
		{"*a*b", "xxaxxb", true},
		{"*a*b", "xxaxxbc", false},
	}
	for _, tc := range cases {
		if got := wildcardMatch(tc.pattern, tc.name); got != tc.want {
			t.Errorf("wildcardMatch(%q, %q) = %v, want %v", tc.pattern, tc.name, got, tc.want)
		}
	}
}

func TestNewDriveRejectsBadNames(t *testing.T) {
	for _, name := range []string{"", "toolongname", `a\b`, "a b", "c:"} {
		if _, err := NewDrive(name, t.TempDir()); err == nil {
			t.Errorf("NewDrive(%q) accepted an invalid name", name)
		}
	}
}

func TestShareRootOpensWithEmptyOrBackslashPath(t *testing.T) {
	d, c, _ := newTestDrive(t)
	for _, p := range []string{"", `\`} {
		id, status := open(t, d, c, p, 0, dispositionOpen, optionDirectoryFile)
		if status != statusSuccess || id == 0 {
			t.Fatalf("opening the share root as %q: status %s, file %d", p, status, id)
		}
	}
}

func TestEveryIRPIsCompleted(t *testing.T) {
	d, c, _ := newTestDrive(t)
	root, _ := open(t, d, c, `\`, 0, dispositionOpen, optionDirectoryFile)

	var notify writer
	notify.u8(0)
	notify.u32(0x17)
	notify.zeros(27)

	var ioctl writer
	ioctl.u32(64)
	ioctl.u32(0)
	ioctl.u32(0x000900A8)
	ioctl.zeros(20)

	var setVolume writer
	setVolume.u32(2)
	setVolume.u32(10)
	setVolume.zeros(24)
	setVolume.zeros(10)

	cases := []struct {
		name         string
		major        irpMajor
		minor        uint32
		body         []byte
		status       ntStatus
		lengthWanted bool
		length       uint32
	}{
		{"notify change directory", irpDirectoryControl, minorNotifyChangeDirectory, notify.buf, statusNotSupported, true, 0},
		{"device control", irpDeviceControl, 0, ioctl.buf, statusSuccess, true, 0},
		{"set volume information", irpSetVolumeInfo, 0, setVolume.buf, statusNotSupported, true, 10},
		{"unknown major", irpMajor(0x14), 0, nil, statusNotSupported, false, 0},
	}
	for _, tc := range cases {
		rep := irp(d, c, t, root, tc.major, tc.minor, tc.body)
		if rep.status != tc.status {
			t.Errorf("%s: status %s, want %s", tc.name, rep.status, tc.status)
		}
		if !tc.lengthWanted {
			continue
		}
		if got := rep.body.u32(); rep.body.err != nil || got != tc.length {
			t.Errorf("%s: length %d (%v), want %d", tc.name, got, rep.body.err, tc.length)
		}
	}
}

func TestOpenRequestsCountsEveryAttemptPerPath(t *testing.T) {
	d, c, dir := newTestDrive(t)
	if err := os.WriteFile(filepath.Join(dir, "agent.exe"), []byte("MZ"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{`\`, `\agent.exe`, `\agent.exe`, `\missing.exe`} {
		open(t, d, c, path, 0, dispositionOpen, 0)
	}
	for rel, want := range map[string]int{"agent.exe": 2, "missing.exe": 1, "never.exe": 0} {
		if got := d.OpenRequests(rel); got != want {
			t.Errorf("OpenRequests(%q) = %d, want %d", rel, got, want)
		}
	}
}

func TestIRPsAreLoggedWithClassPathAndStatus(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	d, c, dir := newTestDrive(t)
	if err := os.WriteFile(filepath.Join(dir, "agent.exe"), []byte("MZ"), 0o644); err != nil {
		t.Fatal(err)
	}
	open(t, d, c, `\missing.exe`, 0, dispositionOpen, 0)
	id, _ := open(t, d, c, `\agent.exe`, 0, dispositionOpen, 0)
	var q writer
	q.u32(fileAttributeTagInformation)
	q.u32(0)
	q.zeros(24)
	irp(d, c, t, id, irpQueryInformation, 0, q.buf)

	want := []string{
		`msg="rdpdr: irp" major=CREATE minor=0 file=0 path=missing.exe status=0xC0000034`,
		`msg="rdpdr: irp" major=CREATE minor=0 file=0 path=agent.exe status=0x00000000`,
		`msg="rdpdr: irp" major=QUERY_INFORMATION minor=0 file=1 path=agent.exe class=35 status=0x00000000`,
	}
	for _, line := range want {
		if !strings.Contains(logs.String(), line) {
			t.Errorf("log lacks %q; got:\n%s", line, logs.String())
		}
	}
}

func TestMalformedIRPStillCompletes(t *testing.T) {
	d, c, _ := newTestDrive(t)
	var truncated writer
	truncated.u32(0)
	truncated.u64(0)
	truncated.u32(0)
	truncated.u32(7)
	truncated.u32(dispositionOpen)
	truncated.u32(0)
	truncated.u32(200)
	if rep := irp(d, c, t, 0, irpCreate, 0, truncated.buf); rep.status != statusInvalidParameter {
		t.Fatalf("truncated create: status %s, want %s", rep.status, statusInvalidParameter)
	}
}
