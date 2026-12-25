// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"log"
	"slices"
	"strings"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/set"
	"github.com/apmckinlay/gsuneido/util/str"
)

func Warnings(query string, q Query) {
	w := warnings(query, q)
	if s := warnStr(query, w); s != "" {
		Warning(s, query)
	}
}

const (
	projectNotUnique = 1
	unionNotDisjoint = 2
	joinManyToMany   = 4
)

func warnStr(query string, w int) string {
	var cb str.CommaBuilder
	if w&projectNotUnique != 0 &&
		!strings.Contains(query, "CHECKQUERY SUPPRESS: PROJECT NOT UNIQUE") {
		cb.Add("PROJECT NOT UNIQUE")
	}
	if w&unionNotDisjoint != 0 &&
		!strings.Contains(query, "CHECKQUERY SUPPRESS: UNION NOT DISJOINT") {
		cb.Add("UNION NOT DISJOINT")
	}
	if w&joinManyToMany != 0 &&
		!strings.Contains(query, "CHECKQUERY SUPPRESS: JOIN MANY TO MANY") {
		cb.Add("JOIN MANY TO MANY")
	}
	return cb.String()
}

func warnings(query string, q Query) int { // recursive
	w := 0
	switch q := q.(type) {
	case *Project:
		if _, ok := q.source.(*Project); ok {
			log.Print("ERROR: transform did not merge project\n", query)
		}
		if !q.unique {
			w |= projectNotUnique
		}
	case *Union:
		if q.disjoint == "" {
			w |= unionNotDisjoint
		}
	case *Join:
		if q.joinType == many_to_many {
			w |= joinManyToMany
		}
	case *LeftJoin:
		if q.joinType == many_to_many {
			w |= joinManyToMany
		}
	case *Where:
		if _, ok := q.source.(*Where); ok {
			log.Print("ERROR: transform did not merge where\n", query)
		}
	case *Extend:
		if _, ok := q.source.(*Extend); ok {
			log.Print("ERROR: transform did not merge extend\n", query)
		}
	case *Rename:
		if _, ok := q.source.(*Rename); ok {
			log.Print("ERROR: transform did not merge rename\n", query)
		}
	}
	switch q := q.(type) {
	case q2i:
		w |= warnings(query, q.Source())
		w |= warnings(query, q.Source2())
	case q1i:
		w |= warnings(query, q.Source())
	}
	return w
}

// UnionRuleWarning warns if a query uses a column from a union
// (or minus or intersect) that is a rule on only one of the sources.
// The results can be wrong, see TestMissingRuleKnownBug.
// It does not detect rules that are not declared in the schema or by extend.
//
// It must be called before Transform, which can eliminate the union.
func UnionRuleWarning(query string, q Query) {
	if strings.Contains(query, "CHECKQUERY SUPPRESS: UNION RULE") {
		return
	}
	var used []string
	unionRules(q, &used)
	if len(used) > 0 {
		Warning("UNION RULE on only one source:", str.Join(", ", used), query)
	}
}

// unionRules returns the current names of the columns of q
// that are a rule on only one source of a union, minus, or intersect.
// It adds the ones that are used by operations to used.
func unionRules(q Query, used *[]string) []string {
	var cols []string
	switch q := q.(type) {
	case q2i:
		cols = set.Union(unionRules(q.Source(), used),
			unionRules(q.Source2(), used))
	case q1i:
		cols = unionRules(q.Source(), used)
	default:
		return nil
	}
	switch q := q.(type) {
	case *Union:
		cols = set.Union(cols, oneRule(q.source1, q.source2))
	case *Minus:
		cols = set.Union(cols, oneRule(q.source1, q.source2))
	case *Intersect:
		cols = set.Union(cols, oneRule(q.source1, q.source2))
	}
	if len(cols) == 0 {
		return nil
	}
	*used = set.Union(*used, set.Intersect(cols, usedCols(q)))
	switch q := q.(type) {
	case *Rename:
		cols = q.renameFwd(cols)
	case *Summarize:
		if !q.wholeRow {
			return nil // the results are stored values
		}
	}
	return set.Intersect(cols, q.Columns())
}

// oneRule returns the columns that are a rule on only one of the sources
func oneRule(src1, src2 Query) []string {
	rules1 := src1.Header().Rules()
	rules2 := src2.Header().Rules()
	return slices.DeleteFunc(
		set.Union(set.Difference(rules1, rules2), set.Difference(rules2, rules1)),
		func(col string) bool { return strings.HasSuffix(col, "_lower!") })
}

// usedCols returns the source columns that an operation depends on
func usedCols(q Query) []string {
	switch q := q.(type) {
	case *Where:
		return q.expr.Columns()
	case *Extend:
		return q.exprCols
	case *Summarize:
		return set.Union(q.by, q.ons)
	case *Sort:
		return q.order
	case *Join:
		return q.by
	case *LeftJoin:
		return q.by
	case *SemiJoin:
		return q.by
	}
	return nil
}
