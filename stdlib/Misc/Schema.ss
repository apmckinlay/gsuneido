// Copyright (C) 2026 Suneido Software Corp. All rights reserved worldwide.
function(table)
	{
	width = 65
	s = ServerEval("Database.Schema", table) // remove ServerEval < BuiltDate 20261030
	if s is ""
		throw "Schema: non-existent table: " $ table
	table, s = s.CutFirst(' ')
	columns, s = s.CutFirst(' ')
	columns = columns[1..-1].Split(',').Remove('-').SortWith!(#UnCapitalize).Join(", ")
	columns = '(' $ columns.WrapLines(width).Join("\n\t\t") $ ')'
	s = s.Replace(`\<(key|index( unique)?)\(`, "\n\t\1 (")
	s = s.Replace(`\) from `, ")\n\t\t// from ")
	return Join("\n\t", table, columns, s.Trim()) $ '\n'
	}
