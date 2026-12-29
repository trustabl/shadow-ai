package endpoint

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/endpoint/internal/safefs"
	"github.com/trustabl/shadow-ai/schema"
)

// jarOf builds a jar from name and content pairs, in that order.
func jarOf(t *testing.T, entries ...string) string {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for i := 0; i+1 < len(entries); i += 2 {
		w, err := z.Create(entries[i])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(entries[i+1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// pluginXML is a descriptor as the marketplace ships it. An empty id leaves
// the element out.
func pluginXML(id, name, version string) string {
	x := "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!-- built -->\n<idea-plugin xmlns:xi=\"http://www.w3.org/2001/XInclude\" require-restart=\"true\">\n"
	if id != "" {
		x += "  <id>" + id + "</id>\n"
	}
	return x + "  <name>" + name + "</name>\n  <version>" + version + "</version>\n" +
		"  <vendor email=\"dev@corp.test\" url=\"https://corp.test\">Acme</vendor>\n" +
		"  <description><![CDATA[<b>Helps</b> with code]]></description>\n" +
		"  <depends optional=\"true\" config-file=\"x.xml\">com.intellij.java</depends>\n" +
		"  <extensions defaultExtensionNs=\"com.intellij\"><tool><id>inner</id><name>Inner</name></tool></extensions>\n</idea-plugin>\n"
}

// pluginJar is a plugin's main jar.
func pluginJar(t *testing.T, id, name, version string) string {
	return jarOf(t, "META-INF/MANIFEST.MF", "Manifest-Version: 1.0\n", "META-INF/other.xml", "<idea-plugin/>",
		"com/acme/Main.class", "\xca\xfe\xba\xbe", "META-INF/plugin.xml", pluginXML(id, name, version))
}

const winPlugins = "C/Users/dana/AppData/Roaming/JetBrains/IntelliJIdea2026.3/plugins/"

// pluginList is "product version path" for each finding.
func pluginList(fs []Finding) []string {
	out := []string{}
	for _, f := range fs {
		p, _ := f.Evidence["path"].(string)
		out = append(out, strings.Join([]string{f.Product.ID, f.Version, p}, " "))
	}
	sort.Strings(out)
	return out
}

func wantPlugins(t *testing.T, s *scanner, want ...string) []Finding {
	t.Helper()
	got := s.jetbrainsPlugins()
	sort.Strings(want)
	if want == nil {
		want = []string{}
	}
	if list := pluginList(got); !reflect.DeepEqual(list, want) {
		t.Errorf("found\n  %s\nwant\n  %s", strings.Join(list, "\n  "), strings.Join(want, "\n  "))
	}
	return got
}

func TestJetBrains_EverySystem(t *testing.T) {
	jar := pluginJar(t, "com.github.copilot", "GitHub Copilot", "1.5.60-243")
	for osName, folders := range map[string][]string{
		"windows": {
			"AppData/Roaming/JetBrains/IntelliJIdea2026.3/plugins/copilot",
			"AppData/Roaming/JetBrains/PyCharmCE2025.2/plugins/copilot",
			"AppData/Roaming/Google/AndroidStudio2025.1.2/plugins/copilot",
		},
		"darwin": {
			"Library/Application Support/JetBrains/WebStorm2026.1/plugins/copilot",
			"Library/Application Support/Google/AndroidStudioPreview2025.3/plugins/copilot",
		},
		"linux": {
			".local/share/JetBrains/GoLand2026.2/copilot",
			".local/share/Google/AndroidStudio2025.1/copilot",
		},
	} {
		for _, dir := range folders {
			t.Run(osName+"/"+dir, func(t *testing.T) {
				env, _ := testEnv(t, osName)
				home := strings.TrimPrefix(strings.Replace(env.Current.Path, ":", "", 1), "/")
				s, _ := browserScanner(t, osName, map[string]string{home + "/" + dir + "/lib/copilot.jar": jar})
				got := wantPlugins(t, s, "github-copilot 1.5.60-243 ~/"+dir)
				wantGaps(t, s, nil)
				if len(got) != 1 {
					return
				}
				want := schema.Evidence{"kind": "installed_app", "app": "GitHub Copilot", "version": "1.5.60-243",
					"publisher": "Acme", "path": "~/" + dir}
				if !reflect.DeepEqual(got[0].Evidence, want) {
					t.Errorf("evidence %v, want %v", got[0].Evidence, want)
				}
				if got[0].Home == nil || got[0].Home.Account != "dana" {
					t.Errorf("home %+v", got[0].Home)
				}
			})
		}
	}
}

func TestJetBrains_WhichPlugin(t *testing.T) {
	lib := jarOf(t, "org/lib/A.class", "x")
	for name, tc := range map[string]struct {
		files map[string]string
		want  []string
		gaps  map[string]int
	}{
		"the folder's name says nothing": {map[string]string{
			winPlugins + "my-notes/lib/a.jar": pluginJar(t, "com.sourcegraph.jetbrains", "Cody", "7.1.0"),
		}, []string{"cody 7.1.0 ~/AppData/Roaming/JetBrains/IntelliJIdea2026.3/plugins/my-notes"}, nil},
		"the descriptor is not in the first jar": {map[string]string{
			winPlugins + "ml-llm/lib/a.jar":            lib,
			winPlugins + "ml-llm/lib/gson-2.8.0.jar":   lib,
			winPlugins + "ml-llm/lib/ml-llm-core.jar":  pluginJar(t, "com.intellij.ml.llm", "JetBrains AI Assistant", "263.1"),
			winPlugins + "ml-llm/lib/resources_en.jar": lib,
		}, []string{"jetbrains-ai-assistant 263.1 ~/AppData/Roaming/JetBrains/IntelliJIdea2026.3/plugins/ml-llm"}, nil},
		"a library carries another plugin's descriptor": {map[string]string{
			winPlugins + "junie/lib/a.jar":     pluginJar(t, "com.github.copilot", "GitHub Copilot", "1.0"),
			winPlugins + "junie/lib/junie.jar": pluginJar(t, "org.jetbrains.junie", "Junie", "263.2"),
		}, []string{"junie 263.2 ~/AppData/Roaming/JetBrains/IntelliJIdea2026.3/plugins/junie"}, nil},
		"one jar and no folder": {map[string]string{
			winPlugins + "ProxyAI.JAR": pluginJar(t, "ee.carlrobert.chatgpt", "ProxyAI", "3.4.0"),
		}, []string{"proxyai 3.4.0 ~/AppData/Roaming/JetBrains/IntelliJIdea2026.3/plugins/ProxyAI.JAR"}, nil},
		"no id, so the name counts": {map[string]string{
			winPlugins + "x/lib/x.jar": pluginJar(t, "", "Claude Code [Beta]", "0.1.14"),
		}, []string{"claude 0.1.14 ~/AppData/Roaming/JetBrains/IntelliJIdea2026.3/plugins/x"}, nil},
		"a known name with an id of its own": {map[string]string{
			winPlugins + "x/lib/x.jar": pluginJar(t, "com.acme.copilot", "GitHub Copilot", "1.0"),
		}, nil, nil},
		"two editors": {map[string]string{
			winPlugins + "junie/lib/junie.jar":                                                pluginJar(t, "org.jetbrains.junie", "Junie", "263.2"),
			"C/Users/dana/AppData/Roaming/JetBrains/GoLand2025.3/plugins/junie/lib/junie.jar": pluginJar(t, "org.jetbrains.junie", "Junie", "253.9"),
		}, []string{"junie 253.9 ~/AppData/Roaming/JetBrains/GoLand2025.3/plugins/junie",
			"junie 263.2 ~/AppData/Roaming/JetBrains/IntelliJIdea2026.3/plugins/junie"}, nil},
		"a version that is not one": {map[string]string{
			winPlugins + "junie/lib/junie.jar": pluginJar(t, "org.jetbrains.junie", "Junie", "${version}"),
		}, []string{"junie  ~/AppData/Roaming/JetBrains/IntelliJIdea2026.3/plugins/junie"}, nil},
		"things that are not plugins": {map[string]string{
			winPlugins + "availables.xml":      "<x/>",
			winPlugins + "empty/":              "",
			winPlugins + "meta/readme.txt":     "x",
			winPlugins + "docs/lib/readme.txt": "x",
			"C/Users/dana/AppData/Roaming/JetBrains/Toolbox/plugins/junie/lib/junie.jar":        pluginJar(t, "org.jetbrains.junie", "Junie", "1"),
			"C/Users/dana/AppData/Roaming/JetBrains/GoLand2025.3-backup/plugins/j/lib/j.jar":    pluginJar(t, "org.jetbrains.junie", "Junie", "1"),
			"C/Users/dana/AppData/Roaming/JetBrains/IntelliJIdea2026.3/options/junie/lib/j.jar": pluginJar(t, "org.jetbrains.junie", "Junie", "1"),
			"C/Users/dana/AppData/Roaming/Acme/IntelliJIdea2026.3/plugins/junie/lib/junie.jar":  pluginJar(t, "org.jetbrains.junie", "Junie", "1"),
		}, nil, nil},
		"a mistake after the id": {map[string]string{
			winPlugins + "x/lib/x.jar": jarOf(t, "META-INF/plugin.xml", "<idea-plugin><id>org.jetbrains.junie</id><version>263.2</version><name>Junie</name><depends"),
		}, []string{"junie 263.2 ~/AppData/Roaming/JetBrains/IntelliJIdea2026.3/plugins/x"}, nil},
		"an id deeper in the file is not the plugin's": {map[string]string{
			winPlugins + "x/lib/x.jar": jarOf(t, "META-INF/plugin.xml", "<idea-plugin><a><id>org.jetbrains.junie</id></a><name>Other</name></idea-plugin>"),
		}, nil, nil},
		"the first id counts": {map[string]string{
			winPlugins + "x/lib/x.jar": jarOf(t, "META-INF/plugin.xml", "<idea-plugin><id>com.acme.x</id><id>org.jetbrains.junie</id></idea-plugin>"),
		}, nil, nil},
		"an id split by a comment": {map[string]string{
			winPlugins + "x/lib/x.jar": jarOf(t, "META-INF/plugin.xml", "<idea-plugin><id> org.jetbrains<!-- x -->.junie\n</id></idea-plugin>"),
		}, []string{"junie  ~/AppData/Roaming/JetBrains/IntelliJIdea2026.3/plugins/x"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := browserScanner(t, "windows", tc.files)
			wantPlugins(t, s, tc.want...)
			wantGaps(t, s, tc.gaps)
		})
	}
}

// A name that evidence cannot hold gives way to the bundle's name, as it does
// for a plugin that a Fleet server reports.
func TestJetBrains_NameEvidenceRefuses(t *testing.T) {
	s, _ := browserScanner(t, "windows", map[string]string{
		winPlugins + "cc/lib/cc.jar": pluginJar(t, "com.anthropic.code.plugin", "Claude Code [Beta]", "0.1.14"),
	})
	got := s.jetbrainsPlugins()
	if len(got) != 1 || got[0].Evidence["app"] != "Claude Code" {
		t.Fatalf("got %+v", got)
	}
}

// A plugin the bundle does not know is not named anywhere.
func TestJetBrains_UnknownIsNeverNamed(t *testing.T) {
	s, _ := browserScanner(t, "windows", map[string]string{
		winPlugins + "acme-helper/lib/acme-helper.jar": pluginJar(t, "com.acme.helper", "Acme Helper", "9.8.7"),
		winPlugins + "junie/lib/junie.jar":             pluginJar(t, "org.jetbrains.junie", "Junie", "263.2"),
	})
	got := s.jetbrainsPlugins()
	raw, err := json.Marshal([]any{got, s.fs.Gaps()})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"acme", "Acme Helper", "9.8.7", "dev@corp.test", "corp.test"} {
		if strings.Contains(string(raw), bad) {
			t.Errorf("%q is in the result: %s", bad, raw)
		}
	}
	if len(got) != 1 {
		t.Errorf("%d findings, want 1", len(got))
	}
	wantGaps(t, s, nil)
}

// lyingJar holds a descriptor that unpacks to n bytes but says it has 100.
func lyingJar(t *testing.T, n int) string {
	t.Helper()
	var packed bytes.Buffer
	fw, err := flate.NewWriter(&packed, flate.BestCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(bytes.Repeat([]byte(" "), n)); err != nil {
		t.Fatal(err)
	}
	if err := fw.Close(); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	w, err := z.CreateRaw(&zip.FileHeader{Name: "META-INF/plugin.xml", Method: zip.Deflate,
		CompressedSize64: uint64(packed.Len()), UncompressedSize64: 100})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(packed.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// What a person could put in a jar's place: each case ends as a gap, and the
// next plugin is still read.
func TestJetBrains_HostileJars(t *testing.T) {
	good := pluginJar(t, "org.jetbrains.junie", "Junie", "263.2")
	many := map[string]string{}
	for i := 0; i <= maxPluginJars; i++ {
		many[fmt.Sprintf("lib%03d.jar", i)] = jarOf(t, "a", "b")
	}
	for name, tc := range map[string]struct {
		jars map[string]string
		gap  string
	}{
		"not a zip":                 {map[string]string{"x.jar": "this is no archive"}, GapUnparsed},
		"an empty file":             {map[string]string{"x.jar": ""}, GapUnparsed},
		"cut in half":               {map[string]string{"x.jar": good[:len(good)/2]}, GapUnparsed},
		"no descriptor":             {map[string]string{"x.jar": jarOf(t, "a.class", "x"), "y.jar": jarOf(t, "b.class", "y")}, GapUnparsed},
		"a descriptor of nothing":   {map[string]string{"x.jar": jarOf(t, "META-INF/plugin.xml", "")}, GapUnparsed},
		"a descriptor with no name": {map[string]string{"x.jar": jarOf(t, "META-INF/plugin.xml", "<idea-plugin/>")}, GapUnparsed},
		"a huge descriptor":         {map[string]string{"x.jar": jarOf(t, "META-INF/plugin.xml", strings.Repeat(" ", maxPluginDescr+1))}, schema.GapSkippedCap},
		"a zip bomb that lies":      {map[string]string{"x.jar": lyingJar(t, 64<<20)}, ""},
		"too many jars":             {many, schema.GapSkippedCap},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{winPlugins + "zz/lib/junie.jar": good}
			for j, content := range tc.jars {
				files[winPlugins+"bad/lib/"+j] = content
			}
			s, _ := browserScanner(t, "windows", files)
			wantPlugins(t, s, "junie 263.2 ~/AppData/Roaming/JetBrains/IntelliJIdea2026.3/plugins/zz")
			g := s.fs.Gaps()
			if tc.gap == "" { // either gap is right for a size that is false
				if g[GapUnparsed]+g[schema.GapSkippedCap] != 1 {
					t.Errorf("gaps %v, want one", g)
				}
				return
			}
			wantGaps(t, s, map[string]int{tc.gap: 1})
		})
	}
}

// notRead is a jar nobody may read.
type notRead struct{ t *testing.T }

func (n notRead) ReadAt([]byte, int64) (int, error) {
	n.t.Error("the jar was read")
	return 0, io.EOF
}

// A sparse file takes no room on the disk and can still say it is terabytes
// long, so its size is judged before anything is made of its contents.
func TestReadDescriptor_JarSize(t *testing.T) {
	if _, err := readDescriptor(notRead{t}, maxJarSize+1); err != errOverLimit {
		t.Errorf("err %v, want %v", err, errOverLimit)
	}
}

// hollow is a file of zeros that ends in tail, as a sparse file can be.
type hollow struct {
	size int64
	tail []byte
}

func (h hollow) ReadAt(p []byte, off int64) (int, error) {
	clear(p)
	if at := h.size - int64(len(h.tail)) - off; at < 0 {
		copy(p, h.tail[-at:])
	} else if at < int64(len(p)) {
		copy(p[at:], h.tail)
	}
	if left := h.size - off; left < int64(len(p)) {
		return int(left), io.EOF
	}
	return len(p), nil
}

// A jar says in its last bytes how many entries it has, and archive/zip sets
// memory aside for that many. One that says more than a scan may read is
// skipped before that.
func TestReadDescriptor_Entries(t *testing.T) {
	const size = 64 << 20
	for entries, over := range map[uint64]bool{maxJarEntries: false, maxJarEntries + 1: true} {
		var tail bytes.Buffer
		for _, v := range []any{
			// The zip64 end of central directory, which holds the count.
			uint32(0x06064b50), uint64(44), uint16(45), uint16(45), uint32(0), uint32(0), entries, entries, uint64(0), uint64(0),
			// The record that says where that one is.
			uint32(0x07064b50), uint32(0), uint64(size - 98), uint32(1),
			// The end of central directory, whose own count is full.
			uint32(0x06054b50), uint16(0), uint16(0), uint16(0xffff), uint16(0xffff), uint32(0), uint32(0), uint16(0),
		} {
			if err := binary.Write(&tail, binary.LittleEndian, v); err != nil {
				t.Fatal(err)
			}
		}
		_, err := readDescriptor(hollow{size, tail.Bytes()}, size)
		if err == nil || (err == errOverLimit) != over {
			t.Errorf("a jar that says it has %d entries: %v", entries, err)
		}
	}
}

// The text of an element can come in as many pieces as the descriptor has room
// for. It is put together without copying it again for each one.
func TestParseDescriptor_TextInPieces(t *testing.T) {
	d := parseDescriptor([]byte(`<idea-plugin><id>org.<!-- a -->jetbrains.<![CDATA[junie]]></id><name>Junie</name></idea-plugin>`))
	if d.id != "org.jetbrains.junie" || d.name != "Junie" {
		t.Errorf("got %+v", d)
	}
	const piece = "a<!---->"
	n := maxPluginDescr/len(piece) - 8
	long := []byte("<idea-plugin><id>" + strings.Repeat(piece, n) + "</id></idea-plugin>")
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	d = parseDescriptor(long)
	runtime.ReadMemStats(&after)
	if used := (after.TotalAlloc - before.TotalAlloc) >> 20; len(d.id) != n || used > 100 {
		t.Errorf("an id of %d bytes used %d MiB; want %d bytes and at most 100 MiB", len(d.id), used, n)
	}
}

// Only the list of entries and the descriptor are read, so a plugin of any
// size costs little; a list of entries over the limit is a gap.
func TestJetBrains_ReadsLittle(t *testing.T) {
	big := jarOf(t, "data.bin", string(randomBytes(3<<20)), "META-INF/plugin.xml", pluginXML("org.jetbrains.junie", "Junie", "263.2"))
	files := map[string]string{winPlugins + "junie/lib/junie.jar": big}
	s, root := browserScanner(t, "windows", files)
	lim := safefs.DefaultLimits()
	lim.MaxAccountBytes = 256 << 10
	s.fs = safefs.New(root, lim, time.Time{}, nil)
	wantPlugins(t, s, "junie 263.2 ~/AppData/Roaming/JetBrains/IntelliJIdea2026.3/plugins/junie")
	wantGaps(t, s, nil)

	entries := []string{"META-INF/plugin.xml", pluginXML("org.jetbrains.junie", "Junie", "263.2")}
	for i := 0; i < 2000; i++ {
		entries = append(entries, fmt.Sprintf("com/acme/generated/VeryLongClassName%06d.class", i), "")
	}
	s, root = browserScanner(t, "windows", map[string]string{winPlugins + "junie/lib/junie.jar": jarOf(t, entries...)})
	lim.MaxAccountBytes = 64 << 10
	s.fs = safefs.New(root, lim, time.Time{}, nil)
	wantPlugins(t, s)
	wantGaps(t, s, map[string]int{schema.GapSkippedCap: 1})
}

// randomBytes is data that does not compress, the same on every run.
func randomBytes(n int) []byte {
	b := make([]byte, n)
	x := uint32(2463534242)
	for i := range b {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		b[i] = byte(x)
	}
	return b
}

func TestJetBrains_LinksNotFollowed(t *testing.T) {
	jar := pluginJar(t, "org.jetbrains.junie", "Junie", "263.2")
	const editor = "home/dana/.local/share/JetBrains/GoLand2026.2"
	for name, tc := range map[string]struct {
		target, link string
		count        int
	}{
		"the JetBrains folder":   {"elsewhere", "home/dana/.local/share/JetBrains", 1},
		"an editor's folder":     {"elsewhere/GoLand2026.2", editor, 1},
		"a plugin":               {"elsewhere/GoLand2026.2/junie", editor + "/junie", 1},
		"a plugin's lib":         {"elsewhere/GoLand2026.2/junie/lib", editor + "/junie/lib", 1},
		"a folder of other data": {"elsewhere", "home/dana/.local/share/JetBrains/Toolbox", 0},
	} {
		t.Run(name, func(t *testing.T) {
			s, root := browserScanner(t, "linux", map[string]string{"elsewhere/GoLand2026.2/junie/lib/junie.jar": jar})
			linkDir(t, filepath.Join(root, filepath.FromSlash(tc.target)), filepath.Join(root, filepath.FromSlash(tc.link)))
			wantPlugins(t, s)
			want := map[string]int{}
			if tc.count > 0 {
				want[safefs.GapLink] = tc.count
			}
			wantGaps(t, s, want)
		})
	}
}

func TestLikelyJars(t *testing.T) {
	got := likelyJars("Kotlin", []string{"resources_en.jar", "gson-2.8.0.jar", "junit-m5.jar", "kotlin-stdlib-1.9.jar",
		"completion-ranking.jar", "kotlin-plugin.jar", "android-base-common.jar", "android.jar", "b.jar", "a.jar"})
	want := []string{"kotlin-plugin.jar", "a.jar", "b.jar", "android.jar", "completion-ranking.jar", "android-base-common.jar",
		"kotlin-stdlib-1.9.jar", "junit-m5.jar", "gson-2.8.0.jar", "resources_en.jar"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}
