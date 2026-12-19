// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

// Package assert helps writing assertions for tests.
// Benefits include brevity, clarity, and helpful error messages.
//
// If .T(t) is specified, failures are reported with t.Error
// which means multiple errors may be reported.
// If .T(t) is not specified, panic is called with the error string.
//
// For example:
//
//	assert.That(a || b)
//	assert.This(x).Is(y)
//	assert.T(t).This(x).Like(y)
//	assert.Msg("first time").That(a || b)
//	assert.T(t).Msg("second").This(fn).Panics("illegal")
//
// Use a variable to avoid specifying .T(t) repeatedly:
//
//	assert := assert.T(t)
//	assert.This(x).Is(y)
package assert

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/apmckinlay/gsuneido/util/dbg"
)

type assert struct {
	t   *testing.T
	msg []any
}

// T specifies a *testing.T to use for reporting errors
func T(t *testing.T) assert {
	return assert{t: t}
}

// Msg adds additional information to print with the error.
// It can be useful with That/True/False where the error is not very helpful.
func Msg(args ...any) assert {
	return assert{msg: args}
}

// Msg adds additional information to print with the error.
// It can be useful with That/True/False where the error is not very helpful.
func (a assert) Msg(args ...any) assert {
	a.msg = args
	return a
}

// Msg adds additional information to print with the error.
// It can be useful with That/True/False where the error is not very helpful.
func (v value) Msg(args ...any) value {
	v.assert.msg = args
	return v
}

// Nil gives an error if the value is not nil.
// It handles nil func/pointer/slice/map/channel using reflect.IsNil
// For performance critical code, consider using That(value == nil)
func Nil(v any) {
	assert{}.This(v).Is(nil)
}

// Nil gives an error if the value is not nil.
// It handles nil func/pointer/slice/map/channel using reflect.IsNil
// For performance critical code, consider using That(value == nil)
func (a assert) Nil(v any) {
	if a.t != nil {
		a.t.Helper()
	}
	a.This(v).Is(nil)
}

// True gives an error if the value is not true.
// True(x) is the same as That(x)
func True(b bool) {
	assert{}.That(b)
}

// True gives an error if the value is not true.
// True(x) is the same as That(x)
func (a assert) True(b bool) {
	if a.t != nil {
		a.t.Helper()
	}
	a.That(b)
}

// False gives an error if the value is not true.
// False(x) is the same as That(!x)
func False(b bool) {
	assert{}.That(!b)
}

// False gives an error if the value is not true.
// False(x) is the same as That(!x)
func (a assert) False(b bool) {
	if a.t != nil {
		a.t.Helper()
	}
	a.That(!b)
}

// That gives an error if the value is not true.
// That(x) is the same as True(x)
func That(cond bool) {
	if !cond {
		log.Println("ERROR: ASSERT FAILED")
		dbg.PrintStack()
		panic("ASSERT FAILED")
	}
}

// That gives an error if the value is not true.
// That(x) is the same as True(x)
func (a assert) That(cond bool) {
	if !cond {
		if a.t != nil {
			a.t.Helper()
		}
		a.fail()
	}
}

// This sets a value to be compared e.g. with Is or Like
func This(v any) value {
	return value{values: []any{v}}
}

// This sets values to be compared e.g. with Is or Like.
// It is usually the actual values and Is gives the expected values.
// When multiple values are provided, Is should provide the same number of expected values.
func (a assert) This(v ...any) value {
	return value{assert: a, values: v}
}

type value struct {
	values []any
	assert assert
}

// Is gives an error if the given expected values are not the same
// as the actual values supplied to This.
// Accepts as equivalent: different nils, different int types,
// and different float types.
// Compares floats via string forms.
// Uses an Equal method if available on the expected value.
// Finally, uses reflect.DeepEqual.
// When multiple values are provided, the number of expected values must match.
func (v value) Is(expected ...any) {
	if len(expected) != len(v.values) {
		if v.assert.t != nil {
			v.assert.t.Helper()
		}
		v.assert.fail(fmt.Sprintf("expected %d values, got %d", len(v.values), len(expected)))
		return
	}

	for i, actual := range v.values {
		if !Is(actual, expected[i]) {
			if v.assert.t != nil {
				v.assert.t.Helper()
			}
			v.assert.fail(
				"expected: ", show(expected[i]),
				"\nactual: ", show(actual))
			return
		}
	}
}

// Isnt gives an error if the given expected value is the same
// as the actual value supplied to This.
// Only works with single values.
func (v value) Isnt(expected any) {
	if len(v.values) != 1 {
		if v.assert.t != nil {
			v.assert.t.Helper()
		}
		v.assert.fail("Isnt only works with single values, got", len(v.values))
		return
	}
	if Is(v.values[0], expected) {
		if v.assert.t != nil {
			v.assert.t.Helper()
		}
		v.assert.fail("expected not: ", show(expected), " but it was")
	}
}

func Is(actual, expected any) bool {
	if isNil(expected) && isNil(actual) {
		return true
	}
	if floatEqual(actual, expected) {
		return true
	}
	if intEqual(actual, expected) {
		return true
	}
	type equal interface {
		Equal(any) bool
	}
	if e, ok := expected.(equal); ok {
		if e.Equal(actual) {
			return true
		}
	} else if reflect.DeepEqual(expected, actual) {
		return true
	}
	return false
}

func floatEqual(x any, y any) bool {
	xf, xok := toFloat64(x)
	if !xok {
		return false
	}
	yf, yok := toFloat64(y)
	if !yok {
		if yi, yok := toInt64(y); yok {
			yf = float64(yi)
		} else {
			return false
		}
	}
	return strconv.FormatFloat(xf, 'e', 9, 32) ==
		strconv.FormatFloat(yf, 'e', 9, 32)
}

func toFloat64(x any) (float64, bool) {
	switch x := x.(type) {
	case float32:
		return float64(x), true
	case float64:
		return x, true
	}
	return 0, false
}

func isNil(x any) bool {
	if x == nil {
		return true
	}
	v := reflect.ValueOf(x)
	switch v.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return v.IsNil()
	}
	return false
}

func intEqual(x any, y any) bool {
	xi, xok := toInt64(x)
	if !xok {
		return false
	}
	yi, yok := toInt64(y)
	return yok && xi == yi
}

func toInt64(x any) (int64, bool) {
	switch x := x.(type) {
	case int:
		return int64(x), true
	case uint:
		return int64(x), true
	case int8:
		return int64(x), true
	case uint8:
		return int64(x), true
	case int16:
		return int64(x), true
	case uint16:
		return int64(x), true
	case int32:
		return int64(x), true
	case uint32:
		return int64(x), true
	case int64:
		return x, true
	case uint64:
		return int64(x), true
	}
	v := reflect.ValueOf(x)
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int(), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return int64(v.Uint()), true
	}
	return 0, false
}

func show(x any) string {
	if _, ok := x.(string); ok {
		return fmt.Sprintf("%#v", x)
	}

	s1 := fmt.Sprintf("%v", x)
	s2 := fmt.Sprintf("%#v", x)
	if s1 != "" && s1[0] == '[' {
		return s2
	}
	if s1 == s2 {
		return s1 + " (" + fmt.Sprintf("%T", x) + ")"
	}
	return s1 + " (" + s2 + ")"
}

// Like compares strings with whitespace standardized.
// Leading and trailing whitespace is removed,
// runs of whitespace are converted to a single space.
// Only works with single values.
func (v value) Like(expected any) {
	if len(v.values) != 1 {
		if v.assert.t != nil {
			v.assert.t.Helper()
		}
		v.assert.fail("Like only works with single values, got", len(v.values))
		return
	}
	exp := expected.(string)
	val := v.values[0].(string)
	if !like(exp, val) {
		if v.assert.t != nil {
			v.assert.t.Helper()
		}
		sep := " "
		if strings.Contains(exp, "\n") || strings.Contains(val, "\n") {
			sep = "\n"
		}
		v.assert.fail("expected:" + sep + exp + "\nbut got:" + sep + val)
	}
}

func like(expected, actual string) bool {
	return canon(actual) == canon(expected)
}

func canon(s string) string {
	s = strings.TrimSpace(s)
	s = leadingSpace.ReplaceAllString(s, "")
	s = trailingSpace.ReplaceAllString(s, "")
	s = whitespace.ReplaceAllString(s, " ")
	return s
}

var leadingSpace = regexp.MustCompile("(?m)^[ \t]+")
var trailingSpace = regexp.MustCompile("(?m)[ \t]+$")
var whitespace = regexp.MustCompile("[ \t]+")

// Panics checks if a function panics
// Only works with single values.
func (v value) Panics(expected string) {
	if len(v.values) != 1 {
		if v.assert.t != nil {
			v.assert.t.Helper()
		}
		v.assert.fail("Panics only works with single values, got", len(v.values))
		return
	}
	e := Catch(v.values[0].(func()))
	if e == nil {
		if v.assert.t != nil {
			v.assert.t.Helper()
		}
		v.assert.fail(fmt.Sprintf("expected panic with '%v' but it did not panic",
			expected))
		return
	}
	if err, ok := e.(error); ok {
		e = err.Error()
	}
	if !strings.Contains(e.(string), expected) {
		if v.assert.t != nil {
			v.assert.t.Helper()
		}
		v.assert.fail(fmt.Sprintf("expected panic with '%v' but got '%v'",
			expected, e))
	}
}

// Catch calls the given function, catching and returning panics
func Catch(f func()) (result any) {
	defer func() {
		if e := recover(); e != nil {
			//dbg.PrintStack()
			result = e
		}
	}()
	f()
	return
}

//-------------------------------------------------------------------

func (a assert) fail(args ...any) {
	if a.t != nil {
		a.t.Helper()
	}
	if len(a.msg) > 0 {
		args = append(append(args, "\nmsg: "), a.msg...)
	}
	s := fmt.Sprintln(args...)
	if a.t == nil {
		dbg.PrintStack()
	}

	if a.t != nil {
		a.t.Error("\nASSERT FAILED " + s)
	} else {
		log.Println("ASSERT FAILED:", s)
		panic("assert failed: " + s)
	}
}

// ShouldNotReachHere logs and panics.
// The return type is so it can be called like panic(ShouldNotReachHere())
// so the compiler knows it doesn't continue
func ShouldNotReachHere() int {
	e := "ASSERT FAILED: should not reach here"
	log.Println(e)
	dbg.PrintStack()
	panic(e)
}

// TestOnlyIndividually skips the test unless -run names it exactly
// e.g. -run TestFoo or -run ^TestFoo$
func TestOnlyIndividually(t *testing.T) {
	t.Helper()
	if f := flag.Lookup("test.run"); f != nil {
		pat, _, _ := strings.Cut(f.Value.String(), "/") // ignore subtests
		pat = strings.TrimSuffix(strings.TrimPrefix(pat, "^"), "$")
		if pat == t.Name() {
			return
		}
	}
	t.Skip("test only runs individually")
}

// SkipIfMissing skips a test or benchmark if a file it depends on
// (e.g. suneido.db) does not exist
func SkipIfMissing(t testing.TB, file string) {
	t.Helper()
	if _, err := os.Stat(file); os.IsNotExist(err) {
		t.Skip("requires", file)
	}
}

// TempCopy copies a file to a temporary directory and returns the new path,
// so potentially destructive tests don't touch the original.
// It skips the test if the file does not exist.
func TempCopy(t testing.TB, file string) string {
	t.Helper()
	SkipIfMissing(t, file)
	src, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	to := filepath.Join(t.TempDir(), filepath.Base(file))
	dst, err := os.Create(to)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(dst, src)
	if e := dst.Close(); err == nil {
		err = e
	}
	if err != nil {
		t.Fatal(err)
	}
	return to
}
