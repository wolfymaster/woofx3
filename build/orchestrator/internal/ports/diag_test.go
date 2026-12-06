package ports

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"reflect"
	"runtime"
	"syscall"
	"testing"

	woofx3config "github.com/wolfymaster/woofx3/common/config"
)

func TestParseExcludedPortRanges(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   []portRange
	}{
		{
			name: "english",
			output: "\r\nProtocol tcp Port Exclusion Ranges\r\n\r\nStart Port    End Port\r\n" +
				"----------    --------\r\n      5357        5357\r\n     50000       50059     *\r\n\r\n" +
				"* - Administered port exclusions.\r\n",
			want: []portRange{{5357, 5357}, {50000, 50059}},
		},
		{
			name: "german headings",
			output: "\nPortausschlussbereiche für das Protokoll \"tcp\"\n\nStartport    Endport\n" +
				"----------    --------\n      1080        1179\n      9101        9200\n\n" +
				"* - Verwaltete Portausschlüsse.\n",
			want: []portRange{{1080, 1179}, {9101, 9200}},
		},
		{
			name: "japanese headings",
			output: "\nプロトコル tcp ポート除外範囲\n\n開始ポート    終了ポート\n" +
				"----------    --------\n     49709       49808\n\n* - 管理されているポートの除外。\n",
			want: []portRange{{49709, 49808}},
		},
		{name: "no ranges", output: "\nProtocol tcp Port Exclusion Ranges\n\nStart Port    End Port\n----------    --------\n\n", want: nil},
		{name: "empty", output: "", want: nil},
		{
			name:   "not ranges",
			output: "1 2 3\n70000 70001\n200 100\n12 x\n80 81 #\n-5 3\n",
			want:   nil,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := parseExcludedPortRanges(test.output); !reflect.DeepEqual(got, test.want) {
				t.Errorf("ranges = %v, want %v", got, test.want)
			}
		})
	}
}

func TestPortInRanges(t *testing.T) {
	ranges := []portRange{{5357, 5357}, {50000, 50059}}
	tests := []struct {
		port int
		want bool
	}{
		{5357, true}, {5356, false}, {50000, true}, {50059, true}, {50060, false}, {9101, false},
	}
	for _, test := range tests {
		if got := portInRanges(test.port, ranges); got != test.want {
			t.Errorf("portInRanges(%d) = %v, want %v", test.port, got, test.want)
		}
	}
}

func TestParseLsofOwner(t *testing.T) {
	tests := []struct {
		name      string
		output    string
		want      PortProcess
		wantFound bool
	}{
		{name: "process with file lines", output: "p1234\ncnode\nf23\n", want: PortProcess{Name: "node", PID: 1234}, wantFound: true},
		{name: "first of two processes", output: "p10\ncnginx\nf6\np11\ncnginx-worker\nf6\n", want: PortProcess{Name: "nginx", PID: 10}, wantFound: true},
		{name: "carriage returns", output: "p77\r\ncPython\r\n", want: PortProcess{Name: "Python", PID: 77}, wantFound: true},
		{name: "no command line", output: "p55\nf3\n", want: PortProcess{PID: 55}, wantFound: true},
		{name: "empty", output: "", wantFound: false},
		{name: "bad pid", output: "pabc\ncnode\n", wantFound: false},
		{name: "command without process", output: "cnode\n", wantFound: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, found := parseLsofOwner(test.output)
			if found != test.wantFound || got != test.want {
				t.Errorf("owner = %+v, %v; want %+v, %v", got, found, test.want, test.wantFound)
			}
		})
	}
}

func TestParseProcNetTCPListeners(t *testing.T) {
	const header = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"
	tests := []struct {
		name    string
		content string
		port    int
		want    []uint64
	}{
		{
			name: "ipv4 listener",
			content: header +
				"   0: 0100007F:238D 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 4242 1 0000000000000000 100 0 0 10 0\n" +
				"   1: 0100007F:238D 0100007F:C350 01 00000000:00000000 00:00000000 00000000  1000        0 5151 1 0000000000000000 20 4 30 10 -1\n",
			port: 9101,
			want: []uint64{4242},
		},
		{
			name: "ipv6 listener",
			content: header +
				"   0: 00000000000000000000000000000000:1F90 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 777 1 0000000000000000 100 0 0 10 0\n",
			port: 8080,
			want: []uint64{777},
		},
		{
			name:    "other port",
			content: header + "   0: 0100007F:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 4242 1\n",
			port:    9101,
			want:    nil,
		},
		{
			name:    "zero inode",
			content: header + "   0: 0100007F:238D 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 0 1\n",
			port:    9101,
			want:    nil,
		},
		{
			name:    "malformed",
			content: header + "garbage line\n   0: 0100007F 00000000:0000 0A a b c d e 9\n   0: 0100007F:ZZZZ 00000000:0000 0A a b c d e 9\n",
			port:    9101,
			want:    nil,
		},
		{name: "empty", content: "", port: 9101, want: nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := parseProcNetTCPListeners(test.content, test.port); !reflect.DeepEqual(got, test.want) {
				t.Errorf("inodes = %v, want %v", got, test.want)
			}
		})
	}
}

func TestParseSocketInode(t *testing.T) {
	tests := []struct {
		link   string
		want   uint64
		wantOK bool
	}{
		{"socket:[12345]", 12345, true},
		{"pipe:[12345]", 0, false},
		{"socket:[12345", 0, false},
		{"socket:[abc]", 0, false},
		{"/dev/null", 0, false},
		{"anon_inode:[eventpoll]", 0, false},
	}
	for _, test := range tests {
		t.Run(test.link, func(t *testing.T) {
			got, ok := parseSocketInode(test.link)
			if got != test.want || ok != test.wantOK {
				t.Errorf("inode = %d, %v; want %d, %v", got, ok, test.want, test.wantOK)
			}
		})
	}
}

// tcpTable builds a GetExtendedTcpTable table of rows (state, port, pid).
func tcpTable(layout tcpTableLayout, rows ...[3]int) []byte {
	table := make([]byte, tcpTableHeaderSize+len(rows)*layout.rowSize)
	binary.LittleEndian.PutUint32(table, uint32(len(rows)))
	for i, fields := range rows {
		row := table[tcpTableHeaderSize+i*layout.rowSize:]
		binary.LittleEndian.PutUint32(row[layout.stateAt:], uint32(fields[0]))
		binary.BigEndian.PutUint16(row[layout.portAt:], uint16(fields[1]))
		binary.LittleEndian.PutUint32(row[layout.owningAt:], uint32(fields[2]))
	}
	return table
}

func TestParseTCPOwnerTable(t *testing.T) {
	const established = 5
	tests := []struct {
		name      string
		table     []byte
		layout    tcpTableLayout
		wantPID   int
		wantFound bool
		wantErr   error
	}{
		{
			name:      "ipv4 listener",
			layout:    tcp4OwnerPIDLayout(),
			table:     tcpTable(tcp4OwnerPIDLayout(), [3]int{mibTCPStateListen, 80, 4}, [3]int{mibTCPStateListen, 9101, 1234}),
			wantPID:   1234,
			wantFound: true,
		},
		{
			name:      "ipv6 listener wins over a connection",
			layout:    tcp6OwnerPIDLayout(),
			table:     tcpTable(tcp6OwnerPIDLayout(), [3]int{established, 9101, 99}, [3]int{mibTCPStateListen, 9101, 1234}),
			wantPID:   1234,
			wantFound: true,
		},
		{
			name:      "connection only",
			layout:    tcp4OwnerPIDLayout(),
			table:     tcpTable(tcp4OwnerPIDLayout(), [3]int{established, 9101, 99}),
			wantPID:   99,
			wantFound: true,
		},
		{
			name:   "no row on the port",
			layout: tcp4OwnerPIDLayout(),
			table:  tcpTable(tcp4OwnerPIDLayout(), [3]int{mibTCPStateListen, 80, 4}),
		},
		{name: "empty table", layout: tcp4OwnerPIDLayout(), table: tcpTable(tcp4OwnerPIDLayout())},
		{name: "no header", layout: tcp4OwnerPIDLayout(), table: []byte{1, 0}, wantErr: errTruncatedTCPTable},
		{
			name:    "fewer rows than counted",
			layout:  tcp4OwnerPIDLayout(),
			table:   tcpTable(tcp4OwnerPIDLayout(), [3]int{mibTCPStateListen, 80, 4})[:20],
			wantErr: errTruncatedTCPTable,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			pid, found, err := parseTCPOwnerTable(test.table, test.layout, 9101)
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("err = %v, want %v", err, test.wantErr)
			}
			if pid != test.wantPID || found != test.wantFound {
				t.Errorf("owner = %d, %v; want %d, %v", pid, found, test.wantPID, test.wantFound)
			}
		})
	}
}

func TestOSErrorOf(t *testing.T) {
	plain := errors.New("not from the OS")
	if text, code := osErrorOf(plain); text != plain.Error() || code != 0 {
		t.Errorf("plain error = %q, %d", text, code)
	}

	wrapped := &net.OpError{Op: "listen", Net: "tcp", Err: os.NewSyscallError("bind", syscall.Errno(98))}
	text, code := osErrorOf(wrapped)
	if code != 98 || text != syscall.Errno(98).Error() {
		t.Errorf("wrapped errno = %q, %d; want %q, 98", text, code, syscall.Errno(98).Error())
	}
}

func TestOSErrorOfAPortInUseHasThePlatformsNumber(t *testing.T) {
	taken := listenLoopback(t)
	_, err := LoopbackOpener{}.Listen(listenerPort(taken))
	if err == nil {
		t.Fatal("binding a port that is in use succeeded")
	}
	text, code := osErrorOf(err)
	if text == "" {
		t.Error("no error text")
	}
	want := map[string]int{"linux": 98, "windows": 10048, "darwin": 48}
	if number, known := want[runtime.GOOS]; known && code != number {
		t.Errorf("error code on %s = %d, want %d", runtime.GOOS, code, number)
	}
}

type fakeOwnerFinder struct {
	owner PortOwner
	err   error
}

func (f fakeOwnerFinder) FindOwner(ctx context.Context, port int) (PortOwner, error) {
	return f.owner, f.err
}

func TestDiagnosePortKeepsWhatTheOwnerLookupFound(t *testing.T) {
	held := HeldPort{Name: "sceneManager", Service: "sceneManager", Key: keySceneManagerPort, Port: 9101, Origin: PortPersisted}
	bindErr := &net.OpError{Op: "listen", Net: "tcp", Err: os.NewSyscallError("bind", syscall.Errno(98))}
	tests := []struct {
		name   string
		finder fakeOwnerFinder
		want   PortDiagnosis
	}{
		{
			name:   "owner found",
			finder: fakeOwnerFinder{owner: PortOwner{Process: &PortProcess{Name: "obs", PID: 7}}},
			want: PortDiagnosis{Service: "sceneManager", Port: 9101, Error: syscall.Errno(98).Error(), ErrorCode: 98,
				Source: SourcePersisted, Key: keySceneManagerPort, Process: &PortProcess{Name: "obs", PID: 7}},
		},
		{
			name:   "lookup failed part way",
			finder: fakeOwnerFinder{owner: PortOwner{Reserved: true}, err: errors.New("no access")},
			want: PortDiagnosis{Service: "sceneManager", Port: 9101, Error: syscall.Errno(98).Error(), ErrorCode: 98,
				Source: SourcePersisted, Key: keySceneManagerPort, Reserved: true},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := diagnosePort(context.Background(), test.finder, discardLogger(), held, SourcePersisted, bindErr)
			if !reflect.DeepEqual(got, test.want) {
				t.Errorf("diagnosis = %+v, want %+v", got, test.want)
			}
		})
	}
}

func TestPortSourceMarshalText(t *testing.T) {
	tests := []struct {
		source PortSource
		want   string
	}{
		{SourceEnv, "env"}, {SourceDotenv, "dotenv"}, {SourceFile, "file"}, {SourcePersisted, "persisted"}, {SourceDynamic, "dynamic"},
	}
	for _, test := range tests {
		got, err := test.source.MarshalText()
		if err != nil || string(got) != test.want {
			t.Errorf("MarshalText(%d) = %q, %v; want %q", test.source, got, err, test.want)
		}
	}
	if _, err := PortSource(0).MarshalText(); !errors.Is(err, errUnknownPortSource) {
		t.Errorf("zero source err = %v, want errUnknownPortSource", err)
	}
}

// listenLoopback holds a loopback port for the rest of the test.
func listenLoopback(t *testing.T) net.Listener {
	t.Helper()
	listener, err := LoopbackOpener{}.Listen(0)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { listener.Close() })
	return listener
}

func listenerPort(listener net.Listener) int {
	return listener.Addr().(*net.TCPAddr).Port
}

func TestPinSourceFollowsTheConfigPrecedence(t *testing.T) {
	tests := []struct {
		name    string
		sources woofx3config.Sources
		want    PortSource
	}{
		{
			name: "environment over everything",
			sources: woofx3config.Sources{Process: map[string]string{keyAPIPort: "1"}, Dotenv: map[string]string{keyAPIPort: "2"},
				File: map[string]string{keyAPIPort: "3"}},
			want: SourceEnv,
		},
		{
			name:    "a blank variable does not count",
			sources: woofx3config.Sources{Process: map[string]string{keyAPIPort: " "}, Dotenv: map[string]string{keyAPIPort: "2"}},
			want:    SourceDotenv,
		},
		{name: "file", sources: woofx3config.Sources{File: map[string]string{keyAPIPort: "3"}}, want: SourceFile},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := PinSource(test.sources, keyAPIPort); got != test.want {
				t.Errorf("PinSource = %v, want %v", got, test.want)
			}
		})
	}
}
