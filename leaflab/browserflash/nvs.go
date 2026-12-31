package browserflash

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"sort"
	"strconv"
	"strings"
)

// Default NVS partition geometry from partitions_ota_4MB.csv.
const (
	NVSPartitionOffset = 0x9000
	NVSPartitionSize   = 0x5000
	NVSPageSize        = 4096
	NVSEntrySize       = 32
	NVSMaxEntries      = 126
)

const (
	nvsPageEmpty  = 0xFFFFFFFF
	nvsPageActive = 0xFFFFFFFE
	nvsPageFull   = 0xFFFFFFFC

	nvsTypeNamespace = 0x01
	nvsTypeStr       = 0x21
	nvsTypeBlobData  = 0x42
	nvsTypeBlobIdx   = 0x48

	nvsKeyMax = 15
)

var (
	// ErrInvalidNVS marks malformed NVS input or a setting that cannot be
	// encoded in the partition.
	ErrInvalidNVS = errors.New("browserflash: invalid NVS")
	// ErrNoSpace marks a settings change that cannot be written power-safely
	// while keeping a free NVS page.
	ErrNoSpace = errors.New("browserflash: no free NVS page")
)

// Changes maps a named setting to its new value. A nil value clears the key;
// a key absent from the map is left unchanged.
type Changes map[string]*string

// Board reports what ParseBoard found in the board's default NVS partition
// (0x9000/0x5000) and identity partition (0x3D0000/0x20000).
type Board struct {
	HasIdentity          bool
	HasCredential        bool
	HasPendingCredential bool
	HasStoredWifi        bool
	HasStickerPassword   bool
	HasAntiRollbackMark  bool

	// StickerPassword is read from the identity partition for display only and
	// must never be logged or sent to LeafLab.
	StickerPassword  string
	AntiRollbackMark uint32
}

// crc32Raw matches esp_rom_crc32_le(0xFFFFFFFF, data, len), which is what
// provision.py's _crc32 computes.
func crc32Raw(data []byte) uint32 {
	return crc32.Update(0xFFFFFFFF, crc32.IEEETable, data)
}

func le32(b []byte) uint32 { return binary.LittleEndian.Uint32(b) }
func le16(b []byte) uint16 { return binary.LittleEndian.Uint16(b) }

func putLE32(b []byte, v uint32) { binary.LittleEndian.PutUint32(b, v) }
func putLE16(b []byte, v uint16) { binary.LittleEndian.PutUint16(b, v) }

func namespaceForKey(key string) string {
	if key == "dev_ota" {
		return "update"
	}
	return "creds"
}

func validateKey(key string) error {
	if key == "" {
		return fmt.Errorf("%w: empty NVS key", ErrInvalidNVS)
	}
	if len(key) > nvsKeyMax {
		return fmt.Errorf("%w: key %q is %d bytes, max %d", ErrInvalidNVS, key, len(key), nvsKeyMax)
	}
	return nil
}

func key16(key string) []byte {
	out := make([]byte, 16)
	copy(out, key)
	return out
}

func packEntry(ns, typ, span uint8, key []byte, data []byte) []byte {
	e := make([]byte, NVSEntrySize)
	e[0] = ns
	e[1] = typ
	e[2] = span
	e[3] = 0xFF // chunk
	copy(e[8:24], key)
	copy(e[24:32], data)
	crcInput := make([]byte, 28)
	copy(crcInput[0:4], e[0:4])
	copy(crcInput[4:28], e[8:32])
	putLE32(e[4:8], crc32Raw(crcInput))
	return e
}

func nsEntry(name string, idx int) ([]byte, error) {
	if err := validateKey(name); err != nil {
		return nil, err
	}
	if idx < 0 || idx > 255 {
		return nil, fmt.Errorf("%w: namespace index %d", ErrInvalidNVS, idx)
	}
	data := make([]byte, 8)
	for i := range data {
		data[i] = 0xFF
	}
	data[0] = byte(idx)
	return packEntry(0, nvsTypeNamespace, 1, key16(name), data), nil
}

func strEntries(ns int, key, value string) ([]byte, error) {
	if err := validateKey(key); err != nil {
		return nil, err
	}
	if ns < 0 || ns > 255 {
		return nil, fmt.Errorf("%w: namespace index %d", ErrInvalidNVS, ns)
	}
	blob := append([]byte(value), 0)
	nData := (len(blob) + NVSEntrySize - 1) / NVSEntrySize
	span := 1 + nData
	if span > 255 {
		return nil, fmt.Errorf("%w: value for %q is too long", ErrInvalidNVS, key)
	}
	data := make([]byte, 8)
	putLE16(data[0:2], uint16(len(blob)))
	putLE16(data[2:4], 0xFFFF)
	putLE32(data[4:8], crc32Raw(blob))
	header := packEntry(uint8(ns), nvsTypeStr, uint8(span), key16(key), data)

	padded := make([]byte, nData*NVSEntrySize)
	for i := range padded {
		padded[i] = 0xFF
	}
	copy(padded, blob)

	out := make([]byte, 0, span*NVSEntrySize)
	out = append(out, header...)
	out = append(out, padded...)
	return out, nil
}

func pageHeader(seq uint32, state uint32) []byte {
	h := make([]byte, 32)
	putLE32(h[0:4], state)
	putLE32(h[4:8], seq)
	h[8] = 0xFE
	for i := 9; i < 28; i++ {
		h[i] = 0xFF
	}
	putLE32(h[28:32], crc32Raw(h[4:28]))
	return h
}

func bitmapEntry(nWritten int) []byte {
	b := make([]byte, 32)
	for i := range b {
		b[i] = 0xFF
	}
	for i := 0; i < nWritten; i++ {
		byteIdx := (2 * i) / 8
		bitIdx := (2 * i) % 8
		b[byteIdx] &^= 1 << bitIdx
	}
	return b
}

type nvsRecKey struct {
	ns  int
	key string
}

type nvsRecord struct {
	ns      int
	key     string
	entries []byte // one or more 32-byte entries, unit-aligned
}

type nvsState struct {
	namespaces map[int]string // idx -> name
	records    []nvsRecord
	recIndex   map[nvsRecKey]int
	pageSeqs   []uint32
	pageSlots  []int
	pageBytes  [][]byte
}

func (s *nvsState) setRecord(ns int, key string, entries []byte) {
	k := nvsRecKey{ns: ns, key: key}
	if i, ok := s.recIndex[k]; ok {
		s.records[i].entries = entries
		return
	}
	s.recIndex[k] = len(s.records)
	s.records = append(s.records, nvsRecord{ns: ns, key: key, entries: entries})
}

// hasLeafLabData reports whether any namespace the firmware stores in is
// declared.
func (s *nvsState) hasLeafLabData() bool {
	for _, name := range s.namespaces {
		switch name {
		case "creds", "identity", "update", "config":
			return true
		}
	}
	return false
}

func (s *nvsState) lookup(nsName, key string) (nvsRecord, bool) {
	for idx, name := range s.namespaces {
		if name != nsName {
			continue
		}
		if i, ok := s.recIndex[nvsRecKey{ns: idx, key: key}]; ok {
			return s.records[i], true
		}
	}
	return nvsRecord{}, false
}

func splitUnits(entries []byte) [][]byte {
	var units [][]byte
	for i := 0; i < len(entries); {
		if i+NVSEntrySize > len(entries) {
			break
		}
		span := int(entries[i+2])
		if span < 1 || i+span*NVSEntrySize > len(entries) {
			break
		}
		units = append(units, entries[i:i+span*NVSEntrySize])
		i += span * NVSEntrySize
	}
	return units
}

func parseNVS(image []byte) (*nvsState, error) {
	st := &nvsState{
		namespaces: map[int]string{},
		recIndex:   map[nvsRecKey]int{},
	}
	if len(image) == 0 {
		return st, nil
	}
	if len(image)%NVSPageSize != 0 {
		return nil, fmt.Errorf("%w: length %d is not a multiple of %d", ErrInvalidNVS, len(image), NVSPageSize)
	}

	type pageRef struct {
		seq  uint32
		slot int
		pg   []byte
	}
	var pages []pageRef
	for off := 0; off+NVSPageSize <= len(image); off += NVSPageSize {
		pg := image[off : off+NVSPageSize]
		if pg[8] != 0xFE || le32(pg[28:32]) != crc32Raw(pg[4:28]) {
			continue
		}
		pages = append(pages, pageRef{seq: le32(pg[4:8]), slot: off / NVSPageSize, pg: pg})
	}
	sort.SliceStable(pages, func(i, j int) bool { return pages[i].seq < pages[j].seq })

	type blobAccum struct {
		idx  []byte
		data map[int][]byte
	}
	blobs := map[nvsRecKey]*blobAccum{}
	var blobOrder []nvsRecKey

	for _, pr := range pages {
		st.pageSeqs = append(st.pageSeqs, pr.seq)
		st.pageSlots = append(st.pageSlots, pr.slot)
		st.pageBytes = append(st.pageBytes, pr.pg)
		pg := pr.pg
		for i := 0; i < NVSMaxEntries; {
			state := (pg[32+(2*i)/8] >> ((2 * i) % 8)) & 3
			if state != 2 {
				i++
				continue
			}
			o := 64 + i*NVSEntrySize
			e := pg[o : o+NVSEntrySize]
			ns := int(e[0])
			typ := e[1]
			span := int(e[2])
			crcInput := make([]byte, 28)
			copy(crcInput[0:4], e[0:4])
			copy(crcInput[4:28], e[8:32])
			if le32(e[4:8]) != crc32Raw(crcInput) || span < 1 || i+span > NVSMaxEntries {
				i++
				continue
			}
			unit := append([]byte(nil), pg[o:o+span*NVSEntrySize]...)
			key := string(e[8:24])
			key = strings.TrimRight(key, "\x00")
			if ns == 0 && typ == nvsTypeNamespace {
				st.namespaces[int(e[24])] = key
			} else if typ == nvsTypeBlobIdx {
				bk := nvsRecKey{ns: ns, key: key}
				b := blobs[bk]
				if b == nil {
					b = &blobAccum{data: map[int][]byte{}}
					blobs[bk] = b
					blobOrder = append(blobOrder, bk)
				}
				b.idx = unit
			} else if typ == nvsTypeBlobData {
				bk := nvsRecKey{ns: ns, key: key}
				b := blobs[bk]
				if b == nil {
					b = &blobAccum{data: map[int][]byte{}}
					blobs[bk] = b
					blobOrder = append(blobOrder, bk)
				}
				b.data[int(e[3])] = unit
			} else {
				st.setRecord(ns, key, unit)
			}
			i += span
		}
	}

	for _, bk := range blobOrder {
		b := blobs[bk]
		if b.idx == nil {
			continue
		}
		count := int(b.idx[28])
		start := int(b.idx[29])
		all := append([]byte(nil), b.idx...)
		ok := true
		for n := 0; n < count; n++ {
			chunk, exists := b.data[start+n]
			if !exists {
				ok = false
				break
			}
			all = append(all, chunk...)
		}
		if !ok {
			continue
		}
		st.setRecord(bk.ns, bk.key, all)
	}
	return st, nil
}

func decodeStr(rec nvsRecord) (string, bool) {
	if len(rec.entries) < NVSEntrySize || rec.entries[1] != nvsTypeStr {
		return "", false
	}
	span := int(rec.entries[2])
	if span < 1 || len(rec.entries) < span*NVSEntrySize {
		return "", false
	}
	n := int(le16(rec.entries[24:26]))
	if n == 0 {
		return "", true
	}
	blob := make([]byte, 0, (span-1)*NVSEntrySize)
	blob = append(blob, rec.entries[NVSEntrySize:]...)
	if n > len(blob) {
		return "", false
	}
	blob = blob[:n]
	if len(blob) > 0 && blob[len(blob)-1] == 0 {
		blob = blob[:len(blob)-1]
	}
	return string(blob), true
}

func (s *nvsState) strValue(nsName, key string) (string, bool) {
	rec, ok := s.lookup(nsName, key)
	if !ok {
		return "", false
	}
	return decodeStr(rec)
}

// buildNVS lays namespaces and records out into a full partition image,
// matching provision.py's build_nvs byte for byte.
func buildNVS(namespaces map[int]string, records []nvsRecord) ([]byte, error) {
	var units [][]byte
	var idxs []int
	for idx := range namespaces {
		idxs = append(idxs, idx)
	}
	sort.Ints(idxs)
	for _, idx := range idxs {
		u, err := nsEntry(namespaces[idx], idx)
		if err != nil {
			return nil, err
		}
		units = append(units, u)
	}
	for _, rec := range records {
		units = append(units, splitUnits(rec.entries)...)
	}

	usablePages := NVSPartitionSize/NVSPageSize - 1
	var pages [][][]byte
	var cur [][]byte
	used := 0
	for _, u := range units {
		n := len(u) / NVSEntrySize
		if used+n > NVSMaxEntries {
			pages = append(pages, cur)
			cur = nil
			used = 0
		}
		if n > NVSMaxEntries {
			return nil, fmt.Errorf("%w: record does not fit in an NVS page", ErrInvalidNVS)
		}
		cur = append(cur, u)
		used += n
	}
	pages = append(pages, cur)
	if len(pages) > usablePages {
		return nil, fmt.Errorf("%w: NVS content needs %d pages, max %d", ErrNoSpace, len(pages), usablePages)
	}

	out := make([]byte, 0, NVSPartitionSize)
	for seq, ents := range pages {
		state := uint32(nvsPageActive)
		if seq < len(pages)-1 {
			state = nvsPageFull
		}
		pg := make([]byte, NVSPageSize)
		for i := range pg {
			pg[i] = 0xFF
		}
		copy(pg[0:32], pageHeader(uint32(seq), state))
		totalEntries := 0
		for _, u := range ents {
			totalEntries += len(u) / NVSEntrySize
		}
		copy(pg[32:64], bitmapEntry(totalEntries))
		off := 64
		for _, u := range ents {
			copy(pg[off:], u)
			off += len(u)
		}
		out = append(out, pg...)
	}
	for len(out) < NVSPartitionSize {
		out = append(out, 0xFF)
	}
	return out, nil
}

// ParseBoard inspects the default NVS partition and the identity partition.
// HasIdentity is true when either partition carries LeafLab identity records.
func ParseBoard(nvs, identityPartition []byte) (Board, error) {
	var b Board
	if len(nvs) > 0 && len(nvs) != NVSPartitionSize {
		return b, fmt.Errorf("%w: NVS length %d, want %d", ErrInvalidNVS, len(nvs), NVSPartitionSize)
	}
	if len(identityPartition) > 0 && len(identityPartition) != IdentityPartitionSize {
		return b, fmt.Errorf("%w: identity length %d, want %d", ErrInvalidNVS, len(identityPartition), IdentityPartitionSize)
	}

	nv, err := parseNVS(nvs)
	if err != nil {
		return b, err
	}
	if v, ok := nv.strValue("identity", "credential"); ok && v != "" {
		b.HasCredential = true
		b.HasIdentity = true
	}
	if v, ok := nv.strValue("identity", "pending_cred"); ok && v != "" {
		b.HasPendingCredential = true
		b.HasIdentity = true
	}
	if v, ok := nv.strValue("identity", "ar_mark"); ok && v != "" {
		if n, err := strconv.ParseUint(v, 10, 32); err == nil {
			b.AntiRollbackMark = uint32(n)
			b.HasAntiRollbackMark = true
			b.HasIdentity = true
		}
	}
	// Creds namespace: a stored network requires wifi_ssid.
	if v, ok := nv.strValue("creds", "wifi_ssid"); ok && v != "" {
		b.HasStoredWifi = true
	}

	if len(identityPartition) > 0 {
		id, err := parseNVS(identityPartition)
		if err != nil {
			return b, err
		}
		if v, ok := id.strValue("identity", "sticker_pw"); ok && v != "" {
			b.StickerPassword = v
			b.HasStickerPassword = true
			b.HasIdentity = true
		}
		if v, ok := id.strValue("identity", "ar_mark"); ok && v != "" {
			if n, err := strconv.ParseUint(v, 10, 32); err == nil {
				if !b.HasAntiRollbackMark || uint32(n) > b.AntiRollbackMark {
					b.AntiRollbackMark = uint32(n)
				}
				b.HasAntiRollbackMark = true
				b.HasIdentity = true
			}
		}
	}
	return b, nil
}

func isErasedPage(pg []byte) bool {
	for _, c := range pg {
		if c != 0xFF {
			return false
		}
	}
	return true
}

// eraseAllMatching marks every NVS entry for (ns, key) across valid pages as
// erased, clearing only the bitmap bits for those entries.
func eraseAllMatching(image []byte, targetIdx int, targetKey string, namespaces map[int]string) {
	for off := 0; off+NVSPageSize <= len(image); off += NVSPageSize {
		pg := image[off : off+NVSPageSize]
		if pg[8] != 0xFE || le32(pg[28:32]) != crc32Raw(pg[4:28]) {
			continue
		}
		for i := 0; i < NVSMaxEntries; {
			state := (pg[32+(2*i)/8] >> ((2 * i) % 8)) & 3
			if state != 2 {
				i++
				continue
			}
			o := 64 + i*NVSEntrySize
			e := pg[o : o+NVSEntrySize]
			span := int(e[2])
			crcInput := make([]byte, 28)
			copy(crcInput[0:4], e[0:4])
			copy(crcInput[4:28], e[8:32])
			if le32(e[4:8]) != crc32Raw(crcInput) || span < 1 || i+span > NVSMaxEntries {
				i++
				continue
			}
			key := strings.TrimRight(string(e[8:24]), "\x00")
			if int(e[0]) == targetIdx && key == targetKey {
				for j := i; j < i+span; j++ {
					byteIdx := (2 * j) / 8
					bitIdx := (2 * j) % 8
					// State 2 (written) -> state 0 (erased).
					bit := (2*j + 1) % 8
					_ = bitIdx
					pg[32+byteIdx] &^= 1 << bit
				}
			}
			i += span
		}
	}
}

func freePageSlots(image []byte) []int {
	var slots []int
	for off := 0; off+NVSPageSize <= len(image); off += NVSPageSize {
		if isErasedPage(image[off : off+NVSPageSize]) {
			slots = append(slots, off/NVSPageSize)
		}
	}
	return slots
}

// ApplySettings returns a new default NVS partition image with only the named
// keys set or cleared. Existing identity records and unrelated namespaces are
// preserved, and a power loss at any point of writing the returned image
// leaves the credential and anti-rollback mark readable.
func ApplySettings(nvs []byte, changes Changes) ([]byte, error) {
	if len(nvs) != NVSPartitionSize {
		return nil, fmt.Errorf("%w: NVS length %d, want %d", ErrInvalidNVS, len(nvs), NVSPartitionSize)
	}
	st, err := parseNVS(nvs)
	if err != nil {
		return nil, err
	}
	out := append([]byte(nil), nvs...)

	nameToIdx := map[string]int{}
	maxIdx := 0
	for idx, name := range st.namespaces {
		nameToIdx[name] = idx
		if idx > maxIdx {
			maxIdx = idx
		}
	}
	nextIdx := maxIdx + 1
	if len(st.namespaces) == 0 {
		nextIdx = 1
	}

	keys := make([]string, 0, len(changes))
	for k := range changes {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var newNS []int
	nsNameByIdx := map[int]string{}
	for _, key := range keys {
		if err := validateKey(key); err != nil {
			return nil, err
		}
		val := changes[key]
		nsName := namespaceForKey(key)
		idx, ok := nameToIdx[nsName]
		if val == nil {
			if !ok {
				continue
			}
			eraseAllMatching(out, idx, key, st.namespaces)
			continue
		}
		if !ok {
			idx = nextIdx
			nextIdx++
			nameToIdx[nsName] = idx
			newNS = append(newNS, idx)
			nsNameByIdx[idx] = nsName
		}
	}
	// Keep namespace declaration order deterministic for new namespaces.
	sort.Ints(newNS)

	var units [][]byte
	for _, idx := range newNS {
		u, err := nsEntry(nsNameByIdx[idx], idx)
		if err != nil {
			return nil, err
		}
		units = append(units, u)
	}
	for _, key := range keys {
		val := changes[key]
		if val == nil {
			continue
		}
		nsName := namespaceForKey(key)
		idx := nameToIdx[nsName]
		u, err := strEntries(idx, key, *val)
		if err != nil {
			return nil, err
		}
		units = append(units, u)
	}
	if len(units) == 0 {
		return out, nil
	}

	// Lay new entries into pages of at most 126 entries.
	var pageChunks [][][]byte
	var cur [][]byte
	used := 0
	for _, u := range units {
		n := len(u) / NVSEntrySize
		if used+n > NVSMaxEntries {
			pageChunks = append(pageChunks, cur)
			cur = nil
			used = 0
		}
		if n > NVSMaxEntries {
			return nil, fmt.Errorf("%w: record does not fit in an NVS page", ErrInvalidNVS)
		}
		cur = append(cur, u)
		used += n
	}
	pageChunks = append(pageChunks, cur)

	free := freePageSlots(nvs)
	if len(free) < len(pageChunks)+1 {
		return nil, fmt.Errorf("%w: need %d free pages plus one spare, have %d", ErrNoSpace, len(pageChunks), len(free))
	}

	var maxSeq uint32
	haveSeq := false
	for _, seq := range st.pageSeqs {
		if !haveSeq || seq > maxSeq {
			maxSeq = seq
			haveSeq = true
		}
	}
	var baseSeq uint32
	if haveSeq {
		baseSeq = maxSeq + 1
	}

	for p, ents := range pageChunks {
		slot := free[p]
		seq := baseSeq + uint32(p)
		state := uint32(nvsPageActive)
		if p < len(pageChunks)-1 {
			state = nvsPageFull
		}
		pg := out[slot*NVSPageSize : (slot+1)*NVSPageSize]
		for i := range pg {
			pg[i] = 0xFF
		}
		copy(pg[0:32], pageHeader(seq, state))
		totalEntries := 0
		for _, u := range ents {
			totalEntries += len(u) / NVSEntrySize
		}
		copy(pg[32:64], bitmapEntry(totalEntries))
		off := 64
		for _, u := range ents {
			copy(pg[off:], u)
			off += len(u)
		}
	}
	return out, nil
}

// applyChanges builds a fresh partition image with only the named keys, the
// equivalent of provision.py's apply_changes on an empty partition.
func applyChanges(changes Changes) ([]byte, error) {
	namespaces := map[int]string{}
	nameToIdx := map[string]int{}
	nextIdx := 1
	keys := make([]string, 0, len(changes))
	for k := range changes {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, key := range keys {
		if err := validateKey(key); err != nil {
			return nil, err
		}
		if changes[key] == nil {
			continue
		}
		nsName := namespaceForKey(key)
		if _, ok := nameToIdx[nsName]; !ok {
			nameToIdx[nsName] = nextIdx
			namespaces[nextIdx] = nsName
			nextIdx++
		}
	}
	var records []nvsRecord
	for _, key := range keys {
		val := changes[key]
		if val == nil {
			continue
		}
		idx := nameToIdx[namespaceForKey(key)]
		u, err := strEntries(idx, key, *val)
		if err != nil {
			return nil, err
		}
		records = append(records, nvsRecord{ns: idx, key: key, entries: u})
	}
	return buildNVS(namespaces, records)
}
