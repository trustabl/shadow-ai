package endpoint

import (
	"archive/zip"
	"bytes"
	"cmp"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/internal/safefs"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// This file finds AI plugins in JetBrains editors and Android Studio. A
// plugin's folder name does not say which plugin it is: the id is in
// META-INF/plugin.xml, inside one of the plugin's jars. The scan may run as
// root and a person can write those jars, so it takes that one entry out of a
// jar and no other, follows no link, and stops at the limits below. A plugin
// the bundle does not know is not named and not counted.

const jetbrainsClass = "jetbrains_plugins"

const (
	maxPluginJars  = 64              // jars looked at in one plugin
	maxJarSize     = 400 << 20       // bytes of one jar; the JetBrains Marketplace takes no larger plugin
	maxJarRead     = 16 << 20        // bytes read from one jar: its list of entries, and the descriptor
	maxJarEntries  = maxJarRead / 46 // entries a jar may say it has; each takes 46 bytes of that list, or more
	maxPluginDescr = 1 << 20         // bytes of the descriptor, unpacked
)

const pluginDescriptor = "META-INF/plugin.xml"

// jetbrainsRoots are the folders that hold one folder per editor version, such
// as IntelliJIdea2026.3. plugins is the folder below it that holds the
// plugins; on Linux the editor's own folder holds them. Android Studio is
// built the same way and keeps its folder under Google.
var jetbrainsRoots = []struct{ os, dir, plugins string }{
	{"windows", "~/AppData/Roaming/JetBrains", "/plugins"},
	{"windows", "~/AppData/Roaming/Google", "/plugins"},
	{"darwin", "~/Library/Application Support/JetBrains", "/plugins"},
	{"darwin", "~/Library/Application Support/Google", "/plugins"},
	{"linux", "~/.local/share/JetBrains", ""},
	{"linux", "~/.local/share/Google", ""},
}

var (
	editorFolder = regexp.MustCompile(`^[A-Za-z]+\d+\.\d+(?:\.\d+)*$`)
	// versionedJar is a jar with a version at the end of its name, as a library has.
	versionedJar = regexp.MustCompile(`(?i)-m?\d[^-]*$`)
)

// jetbrainsPlugins finds the editor plugins the bundle knows in each home.
func (s *scanner) jetbrainsPlugins() []Finding {
	var out []Finding
	for i := range s.homes {
		h := &s.homes[i]
		s.fs.Account(h.Account, h.Path)
		for _, r := range jetbrainsRoots {
			if r.os != s.env.OS {
				continue
			}
			root := s.homePath(*h, r.dir)
			ents, err := s.fs.ReadDir(root, jetbrainsClass)
			if err != nil {
				continue // not there, or ReadDir counted why it was not read
			}
			for _, e := range ents {
				switch {
				case !editorFolder.MatchString(e.Name):
				case e.Link:
					s.fs.Count(safefs.GapLink, 1)
				case e.Dir:
					out = append(out, s.editorPlugins(h, root+"/"+e.Name+r.plugins)...)
				}
			}
		}
	}
	return out
}

// editorPlugins reads one editor's plugins: a folder each, or a single jar.
func (s *scanner) editorPlugins(h *Home, dir string) []Finding {
	ents, err := s.fs.ReadDir(dir, jetbrainsClass)
	if err != nil {
		return nil
	}
	var out []Finding
	for _, e := range ents {
		p := dir + "/" + e.Name
		var d pluginInfo
		ok := false
		switch {
		case e.Link:
			s.fs.Count(safefs.GapLink, 1)
		case e.Dir:
			d, ok = s.pluginFolder(p)
		case !isJar(e.Name):
		case e.Regular:
			d, ok = s.readPlugin(dir, []string{e.Name})
		default:
			s.fs.Count(schema.GapSkippedSpecialFile, 1)
		}
		if !ok {
			continue
		}
		// The editor knows a plugin by its id, and by its name only when it
		// gives no id. A name next to an unknown id is some other plugin.
		key := d.id
		if key == "" {
			key = d.name
		}
		m, known := s.bundle.Match(signatures.Row{Kind: signatures.RowJetBrains, Name: key, Version: d.version})
		if !known {
			continue
		}
		app := d.name
		if !schema.KeepEvidenceValue("installed_app", "app", app) {
			app = m.Product.Name
		}
		v := appVersion(m, d.version)
		out = append(out, Finding{Product: m.Product, Version: v, Home: h,
			Evidence: appEvidence("installed_app", "app", app, "version", v, "publisher", d.vendor,
				"path", reportPath(p, h))})
	}
	return out
}

func isJar(name string) bool { return strings.EqualFold(path.Ext(name), ".jar") }

// pluginFolder reads a plugin that is a folder with its jars in lib.
func (s *scanner) pluginFolder(dir string) (pluginInfo, bool) {
	lib := dir + "/lib"
	ents, err := s.fs.ReadDir(lib, jetbrainsClass)
	if err != nil {
		return pluginInfo{}, false
	}
	var jars []string
	for _, e := range ents {
		switch {
		case !isJar(e.Name), e.Dir:
		case e.Link:
			s.fs.Count(safefs.GapLink, 1)
		case e.Regular:
			jars = append(jars, e.Name)
		default:
			s.fs.Count(schema.GapSkippedSpecialFile, 1)
		}
	}
	return s.readPlugin(lib, likelyJars(path.Base(dir), jars))
}

// likelyJars sorts a plugin's jars so that the one with the descriptor comes
// early, in the order the editor itself looks: a jar of translated resources
// last, a jar with a version in its name after one without, a jar named like
// the plugin's folder first, then the shorter name.
func likelyJars(folder string, jars []string) []string {
	folder = strings.ToLower(folder)
	rank := make(map[string]int, len(jars))
	for _, jar := range jars {
		n := strings.ToLower(jar)
		if strings.HasPrefix(n, "resources") {
			rank[jar] += 4
		}
		if versionedJar.MatchString(n) {
			rank[jar] += 2
		}
		if !strings.HasPrefix(n, folder) {
			rank[jar]++
		}
	}
	slices.SortFunc(jars, func(a, b string) int {
		return cmp.Or(cmp.Compare(rank[a], rank[b]), cmp.Compare(len(a), len(b)), cmp.Compare(a, b))
	})
	return jars
}

// readPlugin reads the descriptor from the first of a plugin's jars that has
// one. A plugin whose descriptor cannot be read is counted once.
func (s *scanner) readPlugin(dir string, jars []string) (pluginInfo, bool) {
	if len(jars) == 0 {
		return pluginInfo{}, false // not a plugin
	}
	counted := false
	for i, j := range jars {
		if i == maxPluginJars {
			s.fs.Count(schema.GapSkippedCap, 1)
			counted = true
			break
		}
		data, err := s.fs.ReadParts(dir+"/"+j, jetbrainsClass, maxJarRead, readDescriptor)
		switch {
		case err == nil:
			if d := parseDescriptor(data); d.id != "" || d.name != "" {
				return d, true
			}
		case errors.Is(err, errOverLimit):
			s.fs.Count(schema.GapSkippedCap, 1)
			counted = true
		case errors.Is(err, safefs.ErrSkipped), errors.Is(err, safefs.ErrDenied), errors.Is(err, safefs.ErrDeadline):
			counted = true // by ReadParts
		}
	}
	if !counted {
		s.fs.Count(GapUnparsed, 1)
	}
	return pluginInfo{}, false
}

var (
	errNoDescriptor = errors.New("the jar has no plugin descriptor")
	errOverLimit    = errors.New("the jar or its plugin descriptor is over the size limit")
)

// readDescriptor takes the plugin descriptor out of a jar.
func readDescriptor(f io.ReaderAt, size int64) ([]byte, error) {
	// archive/zip sets memory aside for every entry the jar says it has, as
	// long as its size could hold them, and a sparse file can have any size.
	if size > maxJarSize {
		return nil, errOverLimit
	}
	z, err := zip.NewReader(entryLimit{f}, size)
	if err != nil {
		return nil, err
	}
	for _, e := range z.File {
		if e.Name != pluginDescriptor {
			continue
		}
		if e.UncompressedSize64 > maxPluginDescr {
			return nil, errOverLimit
		}
		rc, err := e.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		// The size the jar states can be false, so unpacking stops on its own.
		data, err := io.ReadAll(io.LimitReader(rc, maxPluginDescr+1))
		if len(data) > maxPluginDescr {
			return nil, errOverLimit
		}
		return data, err
	}
	return nil, errNoDescriptor
}

// entryLimit stops archive/zip at a jar that says it has more entries than a
// scan may read. A jar says so, for more than 65,535, in a record of its own,
// the zip64 end of central directory. This sees the record as archive/zip
// reads it, before any memory is set aside.
type entryLimit struct{ io.ReaderAt }

func (l entryLimit) ReadAt(p []byte, off int64) (int, error) {
	n, err := l.ReaderAt.ReadAt(p, off)
	if n >= 40 && string(p[:4]) == "PK\x06\x06" && binary.LittleEndian.Uint64(p[32:]) > maxJarEntries {
		return 0, errOverLimit
	}
	return n, err
}

// pluginInfo is all that is kept of a plugin descriptor.
type pluginInfo struct{ id, name, version, vendor string }

// parseDescriptor reads the four elements right below the root that say which
// plugin this is, and stops once it has them. A mistake further down the file
// takes nothing from them.
func parseDescriptor(data []byte) pluginInfo {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false
	dec.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil }
	var d pluginInfo
	fields := map[string]*string{"id": &d.id, "name": &d.name, "version": &d.version, "vendor": &d.vendor}
	var into *string
	var text []byte // of the element into is for: it can come in many pieces
	end := func() {
		if into != nil {
			*into = strings.TrimSpace(string(text))
			into, text = nil, text[:0]
		}
	}
	depth := 0
	for len(fields) > 0 || into != nil {
		t, err := dec.Token()
		if err != nil {
			break
		}
		switch t := t.(type) {
		case xml.StartElement:
			end()
			depth++
			if depth == 2 {
				into = fields[t.Name.Local]
				delete(fields, t.Name.Local) // the first one counts
			}
		case xml.EndElement:
			end()
			depth--
		case xml.CharData:
			if into != nil {
				text = append(text, t...)
			}
		}
	}
	return d
}
