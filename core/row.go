// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

import (
	"fmt"
	"math"
	"strings"
	"unsafe"

	"slices"

	"github.com/apmckinlay/gsuneido/util/ascii"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/hacks"
	"github.com/apmckinlay/gsuneido/util/multi"
	"github.com/apmckinlay/gsuneido/util/set"
	"github.com/apmckinlay/gsuneido/util/slc"
	"github.com/apmckinlay/gsuneido/util/str"
)

// Row is the result of database queries.
// It holds record pointers so that operations e.g. join
// can avoid building new records. Nil pointers represent missing records.
type Row struct {
	multi.Ptrs[byte]
}

// Eof reports whether row is the end-of-query sentinel.
func (row Row) Eof() bool {
	return row.Len() == 0
}

func NewRow(rec Record) Row {
	var p *byte
	if rec != "" {
		p = unsafe.StringData(string(rec))
	}
	return Row{multi.New(p)}
}

// Get returns a record without copying or allocating.
func (row Row) Get(i int) Record {
	p := row.Ptrs.Get(i)
	if p == nil {
		return ""
	}
	return Record(unsafe.String(p, RecLenPtr(p)))
}

func (row Row) With(rec Record) Row {
	var p *byte
	if rec != "" {
		p = unsafe.StringData(string(rec))
	}
	return Row{multi.With(row.Ptrs, p)}
}

func JoinRows(row1, row2 Row) Row {
	return Row{multi.Join(row1.Ptrs, row2.Ptrs)}
}

// NilsRow returns a Row of n nil pointers
func NilsRow(n int) Row {
	return Row{multi.Nils[byte](n)}
}

func (row Row) String() string {
	var sb strings.Builder
	sb.WriteByte('[')
	for i := range row.Len() {
		if i > 0 {
			sb.WriteByte(' ')
		}
		sb.WriteString(row.Get(i).String())
	}
	sb.WriteByte(']')
	return sb.String()
}

// GetVal is used by query summarize and expr.
//   - returns "" for fld not in hdr.Columns
//   - returns stored value for Fields (rule ignored)
//   - calls rule for Columns not in Fields
func (row Row) GetVal(hdr *Header, fld string, th *Thread, tran *SuTran) Value {
	// only check the requested column, not the target of a PackForward,
	// because that may have been removed or renamed
	if !slices.Contains(hdr.Columns, fld) {
		return EmptyStr
	}
	col := fld
	for {
		if raw, ok := row.getRaw2(hdr, fld); ok {
			if name, ok := PackedForward(raw); ok {
				if prev, stale := row.staleForward(hdr, name); stale {
					val := SuRecordFromRow(row, hdr, "", tran, 0).Get(th, StrVal(fld))
					if prev == "" { // fwdRule does not warn for empty
						forwardWarning(col, name, "", val)
					}
					return val
				}
				fld = name
				continue
			}
			return Unpack(raw)
		}
		if strings.HasSuffix(fld, "_lower!") {
			base := fld[:len(fld)-7]
			x, _ := row.getRaw2(hdr, base)
			val := Unpack(x)
			return StrVal(str.ToLower(ToStr(val)))
		}
		if hasRule(th, fld) {
			val := SuRecordFromRow(row, hdr, "", tran, 0).Get(th, StrVal(fld))
			if !slices.Contains(hdr.Columns, fld) {
				forwardWarning(col, fld, "", val) // GetVal used to return ""
			}
			return val
		}
		return EmptyStr
	}
}

// GetRaw handles _lower! but does NOT handle rules or PackForward.
// It is used by SuRecord Get.
func (row Row) GetRaw(hdr *Header, fld string) string {
	if strings.HasSuffix(fld, "_lower!") {
		base := fld[:len(fld)-7]
		x, _ := row.getRaw2(hdr, base)
		return lowerRaw(x)
	}
	x, _ := row.getRaw2(hdr, fld)
	return x
}

// GetRawVal is like GetVal (i.e. handles rules) but returns a raw/packed value.
func (row Row) GetRawVal(hdr *Header, fld string, th *Thread, tran *SuTran) string {
	var rec *SuRecord
	return getRawVal(row, hdr, fld, th, tran, &rec)
}

// GetRawValRec is like GetRawVal but it uses rec to evaluate rules,
// creating it if it is nil and a rule is required.
// Using the same rec for several fields of a row means that
// rules that other rules depend on are only evaluated once, like RowRec.
func (row Row) GetRawValRec(hdr *Header, fld string, th *Thread, tran *SuTran,
	rec **SuRecord) string {
	return getRawVal(row, hdr, fld, th, tran, rec)
}

// RowRec resolves raw values for multiple fields from a Row,
// sharing a single lazily-built SuRecord for derived (rule) fields.
type RowRec struct {
	row  Row
	hdr  *Header
	th   *Thread
	tran *SuTran
	rec  *SuRecord
}

// NewRowRec returns a RowRec that shares one SuRecord for rule evaluation.
func NewRowRec(row Row, hdr *Header, th *Thread, tran *SuTran) RowRec {
	return RowRec{row: row, hdr: hdr, th: th, tran: tran}
}

// GetRawVal is like Row.GetRawVal but reuses the shared SuRecord
// so rules are evaluated only once per RowRec.
func (rr *RowRec) GetRawVal(fld string) string {
	return getRawVal(rr.row, rr.hdr, fld, rr.th, rr.tran, &rr.rec)
}

func getRawVal(row Row, hdr *Header, fld string, th *Thread, tran *SuTran,
	rec **SuRecord) string {
	for {
		if raw, ok := row.getRaw2(hdr, fld); ok {
			if name, ok := PackedForward(raw); ok {
				if prev, stale := row.staleForward(hdr, name); stale {
					raw := recGetRaw(row, hdr, fld, th, tran, rec)
					if prev == "" && raw != "" { // fwdRule does not warn for empty
						forwardWarning(fld, name, "", Unpack(raw))
					}
					return raw
				}
				fld = name
				continue
			}
			return raw
		}
		if strings.HasSuffix(fld, "_lower!") {
			base := fld[:len(fld)-7]
			x, _ := row.getRaw2(hdr, base)
			return lowerRaw(x)
		}
		if hasRule(th, fld) {
			return recGetRaw(row, hdr, fld, th, tran, rec)
		}
		return ""
	}
}

// FieldAt is the location of a stored field in a Row.
// It is used to get the same field from many rows
// without a Header lookup each time.
// Unlike Header, it is safe to use concurrently.
type FieldAt struct {
	at rowAt
}

// FieldsAt returns the locations of cols, for use with Row.GetRawAt
func (hdr *Header) FieldsAt(cols []string) []FieldAt {
	result := make([]FieldAt, len(cols))
	for i, col := range cols {
		at, _ := hdr.find(col)
		result[i] = FieldAt{at: at}
	}
	return result
}

// GetRawAt is a fast path for GetRawVal.
// It returns false if GetRawVal is required
// i.e. for rules, _lower!, PackForward, and nil records from Union.
func (row Row) GetRawAt(fa FieldAt) (string, bool) {
	if fa.at == missing {
		return "", false
	}
	rec := row.Get(int(fa.at.Reci))
	if rec == "" {
		return "", false
	}
	raw := rec.GetRaw(int(fa.at.Fldi))
	return raw, !PackedIsForward(raw)
}

func recGetRaw(row Row, hdr *Header, fld string, th *Thread, tran *SuTran,
	rec **SuRecord) string {
	if *rec == nil {
		*rec = SuRecordFromRow(row, hdr, "", tran, 0)
	}
	v := (*rec).Get(th, StrVal(fld))
	return Pack(v.(Packable))
}

// staleForward returns whether the target name of a PackForward
// now belongs to a stored field.
// Extend only creates forwards to columns that are not stored,
// so this means the original was removed or renamed and the name was reused.
// Following the name would get the wrong value, or loop forever
// if it leads back to the same field.
// It also returns the packed value of the stored field.
func (row Row) staleForward(hdr *Header, name string) (string, bool) {
	return row.getRaw2(hdr, name)
}

// forwardWarning is to find queries that were affected by fixing
// a PackForward where the target was removed or renamed.
// prev is the packed value that would have been returned previously.
func forwardWarning(col, rule, prev string, val Value) {
	if PackedIsForward(prev) {
		prev = "" // the result from SuRecord, otherwise it was an infinite loop
	}
	prevVal := Unpack(prev)
	if val.Equal(prevVal) {
		return
	}
	Warning(fmt.Sprintf("query extend forward: %s = %s, was: %.50s, now: %.50s",
		col, rule, prevVal, val))
}

func lowerRaw(x string) string {
	if x == "" || !PackedIsStr(x) {
		return x
	}
	hasUpper := false
	for i := range len(x) {
		hasUpper = hasUpper || ascii.IsUpper(x[i])
	}
	if !hasUpper {
		return x
	}
	buf := make([]byte, len(x))
	for i := range len(buf) { // the (non-letter) tag is unchanged
		buf[i] = ascii.ToLower(x[i])
	}
	return hacks.BStoS(buf)
}

func hasRule(th *Thread, key string) bool {
	if th == nil || !validRule(key) {
		return false
	}
	return Global.FindName(th, "Rule_"+key) != nil
}

// getRaw2 gets a stored field.
// It handles a field having multiple possible locations
// due to union supplying one of two records.
// It returns false if fld is not in hdr.Fields i.e. derived (non-stored) fields.
func (row Row) getRaw2(hdr *Header, fld string) (string, bool) {
	// find will only return the first possible location
	at, ok := hdr.find(fld)
	if !ok {
		return "", false
	}
	if rec := row.Get(int(at.Reci)); rec != "" { // not empty side of union
		return rec.GetRaw(int(at.Fldi)), true
	}
	// handle nil records from Union
	n := min(row.Len(), len(hdr.Fields))
	for reci := int(at.Reci + 1); reci < n; reci++ {
		if rec := row.Get(reci); rec != "" {
			if fldi := slices.Index(hdr.Fields[reci], fld); fldi >= 0 {
				return rec.GetRaw(fldi), true
			}
		}
	}
	return "", false
}

// EqualRecs returns true if the component records have equal contents.
// WARNING: this is not general equality, for that see EqualRows.
func (row Row) EqualRecs(row2 Row) bool {
	if row == row2 {
		return true
	}
	if row.Len() != row2.Len() {
		return false
	}
	for i := range row.Len() {
		if row.Ptrs.Get(i) == row2.Ptrs.Get(i) { // compare pointers
			continue
		}
		if row.Get(i) != row2.Get(i) { // compare Record's
			return false
		}
	}
	return true
}

//-------------------------------------------------------------------

// Header specifies the fields (physical) and columns (logical) for a query
type Header struct {
	// cache the location of fields.
	// WARNING: assumed to not be concurrent (no locking)
	cache map[string]rowAt
	// Fields is the physical fields, including deleted ("-")
	Fields [][]string
	// Columns is the logical fields
	Columns []string
}

// rowAt specifies the position of a field within a Row
type rowAt struct {
	Reci int16
	Fldi int16
}

func NewHeader(fields [][]string, columns []string) *Header {
	return &Header{Fields: fields, Columns: columns}
}

func SimpleHeader(fields []string) *Header {
	return NewHeader([][]string{fields}, fields)
}

func (hdr *Header) Dup() *Header {
	if hdr == nil {
		return nil
	}
	return NewHeader(hdr.Fields, hdr.Columns)
}

// JoinHeaders appends the fields, and unions the columns.
// It is used by Join and Union.
// WARNING: if field on one and rule on the other,
// the result will look like it's a field.
// See also: Header.Rules
func JoinHeaders(x, y *Header) *Header {
	fields := slc.With(x.Fields, y.Fields...)
	columns := set.Union(x.Columns, y.Columns)
	return NewHeader(fields, columns)
}

// Rules is a list of the derived columns.
// i.e. columns that are not fields.
// WARNING: This is not exact after JoinHeaders (Join and Union).
// Rules will *not* include columns that are fields on one source
// and rules on the other source.
func (hdr *Header) Rules() []string {
	rules := []string{}
	for _, col := range hdr.Columns {
		if !hdr.HasField(col) {
			rules = append(rules, col)
		}
	}
	return rules
}

func (hdr *Header) HasField(col string) bool {
	for _, fields := range hdr.Fields {
		if slices.Contains(fields, col) {
			return true
		}
	}
	return false
}

// find returns the location of the first occurrence of fld in hdr.Fields
// and caches the result. (Multiple occurrences come from union.)
func (hdr *Header) find(fld string) (rowAt, bool) {
	if at, ok := hdr.cache[fld]; ok {
		return at, at != missing
	}
	if hdr.cache == nil {
		hdr.cache = make(map[string]rowAt)
	}
	for reci, fields := range hdr.Fields {
		if fldi := slices.Index(fields, fld); fldi >= 0 {
			at := rowAt{Reci: int16(reci), Fldi: int16(fldi)}
			hdr.cache[fld] = at
			return at, true
		}
	}
	hdr.cache[fld] = missing
	return missing, false
}

var missing = rowAt{Reci: 0, Fldi: math.MaxInt16}

func (hdr *Header) HasDeleted() bool {
	_, ok := hdr.find("-") // will cache if found
	return ok
}

// GetFields preserves the first list's layout (for updates), including deleted "-",
// then appends fields from subsequent lists without deleted slots or duplicates.
// See also [Header.Physical]
func (hdr *Header) GetFields() []string {
	if len(hdr.Fields) == 1 {
		return slices.Clip(hdr.Fields[0])
	}
	result := make([]string, 0, len(hdr.Columns))
	result = append(result, hdr.Fields[0]...)
	for _, fields := range hdr.Fields[1:] {
		for _, fld := range fields {
			if fld != "-" && !slices.Contains(result, fld) {
				result = append(result, fld)
			}
		}
	}
	return result
}

// EqualRows compares two rows with the same header, by hdr.Columns
func (hdr *Header) EqualRows(r1, r2 Row, th *Thread, st *SuTran) bool {
	return EqualRows(hdr, r1, hdr, r2, hdr.Columns, th, st)
}

// EqualRows compares two rows with possibly different headers, by cols
func EqualRows(hdr1 *Header, r1 Row, hdr2 *Header, r2 Row, cols []string,
	th *Thread, st *SuTran) bool {
	rr1 := NewRowRec(r1, hdr1, th, st)
	rr2 := NewRowRec(r2, hdr2, th, st)
	for _, col := range cols {
		if rr1.GetRawVal(col) != rr2.GetRawVal(col) {
			return false
		}
	}
	return true
}

// func (hdr *Header) Equal(hdr2 *Header) bool {
// 	if !slices.Equal(hdr.Columns, hdr2.Columns) {
// 		return false
// 	}
// 	if len(hdr.Fields) != len(hdr2.Fields) {
// 		return false
// 	}
// 	for i := range hdr.Fields {
// 		if !slices.Equal(hdr.Fields[i], hdr2.Fields[i]) {
// 			return false
// 		}
// 	}
// 	return true
// }

// Schema is GetFields() plus derived columns with rules capitalized
// WARNING: This is not exact with Query2.
// Rules will *not* include columns that are rules on one source
// but fields on the other source.
func (hdr *Header) Schema() []string {
	fields := hdr.GetFields()
	return hdr.AppendDerived(fields)
}

func (hdr *Header) AppendDerived(fields []string) []string {
	for _, col := range hdr.Columns {
		if !slices.Contains(fields, col) {
			if !strings.HasSuffix(col, "_lower!") {
				col = str.Capitalize(col)
			}
			fields = append(fields, col)
		}
	}
	assert.That(!slices.Contains(fields, ""))
	return fields
}

// Physical is the flattened Fields without deleted ("-") or duplicates
// See also [Header.GetFields]
func (hdr *Header) Physical() []string {
	if len(hdr.Fields) == 1 && !slices.Contains(hdr.Fields[0], "-") {
		return slices.Clip(hdr.Fields[0])
	}
	result := make([]string, 0, len(hdr.Columns))
	for i, flds := range hdr.Fields {
		for _, fld := range flds {
			if fld != "-" && (i == 0 || !slices.Contains(result, fld)) {
				result = append(result, fld)
			}
		}
	}
	return result
}

// RowStr is used for debugging. It includes "" values.
func RowStr(hdr *Header, row Row) string {
	if row.Eof() {
		return "Row(nil)"
	}
	cols := slices.Clone(hdr.Columns)
	slices.Sort(cols)
	th := &Thread{}
	var sb strings.Builder
	sb.WriteString("Row{")
	sep := ""
	for _, col := range cols {
		val := row.GetVal(hdr, col, th, nil)
		fmt.Fprint(&sb, sep, col, "=", val.String())
		sep = " "
	}
	sb.WriteByte('}')
	return sb.String()
}
