package eql

import (
	"fmt"
	"strings"
	"testing"
)

type structuredRecipe struct{ name, query string }

// This is an explicit retention map, not a random sample or semantic oracle.
// Products below exhaust the named small axes only. They do not exhaust EQL
// syntax, arbitrary expression trees, byte edits, or cross-family interactions.
func structuredRecipes() []structuredRecipe {
	var recipes []structuredRecipe
	add := func(name, query string) { recipes = append(recipes, structuredRecipe{name, query}) }
	for poolIndex, pool := range [][]string{fuzzSeeds, roundTripQueries, realWorldQueries} {
		for i, query := range pool {
			add(fmt.Sprintf("base/pool%d/index%d", poolIndex, i), query)
		}
	}
	for fieldIndex, field := range stressFields {
		for _, optional := range []bool{false, true} {
			name := fmt.Sprintf("leaf/field%d/optional%t", fieldIndex, optional)
			if optional {
				field = "?" + field
			}
			for i, value := range stressStrings {
				for variant, expression := range []string{
					fmt.Sprintf("%s == %q", field, value), fmt.Sprintf("%s : %q", field, value),
					fmt.Sprintf("%s in (%q, %q)", field, value, stressStrings[(i+1)%len(stressStrings)]), fmt.Sprintf("%s like~ %q", field, value),
				} {
					add(fmt.Sprintf("%s/string%d/variant%d", name, i, variant), "process where "+expression)
				}
			}
			for _, number := range []int{0, 65535} {
				add(fmt.Sprintf("%s/number%d", name, number), fmt.Sprintf("process where %s != %d", field, number))
			}
			for _, number := range []int{0, 99} {
				add(fmt.Sprintf("%s/length%d", name, number), fmt.Sprintf("process where length(%s) > %d", field, number))
			}
			add(name+"/cidr", fmt.Sprintf("process where cidrMatch(%s, %q)", field, "10.0.0.0/8"))
			add(name+"/bare", "process where "+field)
		}
	}
	for _, category := range stressCategories {
		add("category/"+category, category+` where x == "yes"`)
	}
	for _, item := range []struct{ name, query string }{
		{"and", `a == 1 and b == 2`}, {"or", `a == 1 or b == 2`}, {"not", `not a == 1`}, {"group", `(a == 1)`},
		{"and-or", `a == 1 and (b == 2 or c == 3)`}, {"not-group", `not (a == 1 or b == 2)`},
		{"depth4", `not (a == 1 and (b == 2 or c == 3))`}, {"depth4-leaf", `((((a == 1))))`},
	} {
		name, expression := item.name, item.query
		add("expression/"+name, "process where "+expression)
	}
	for _, kind := range []string{"sequence", "join", "sample"} {
		for terms := 2; terms <= 4; terms++ {
			for _, keys := range []bool{false, true} {
				query := kind
				if keys {
					query += " by host.id"
				}
				for i := 0; i < terms; i++ {
					query += " [" + stressCategories[i] + " where a == 1]"
					if keys {
						query += " by process.pid"
					}
				}
				name := fmt.Sprintf("correlation/%s/terms%d/keys%t", kind, terms, keys)
				add(name, query)
				if kind != "sample" {
					add(name+"/until", query+" until [process where z == 1]")
				}
			}
		}
	}
	// Independent key toggles: the compact main matrix above selects both or
	// neither; these named cases retain global-only and local-only interactions.
	for _, kind := range []string{"sequence", "join", "sample"} {
		add("correlation/"+kind+"/global-only", kind+" by host.id [a where x == 1] [b where y == 2]")
		add("correlation/"+kind+"/local-only", kind+" [a where x == 1] by process.pid [b where y == 2] by process.pid")
	}
	for _, unit := range []string{"s", "m", "h", "d"} {
		for _, span := range []int{1, 60} {
			add(fmt.Sprintf("maxspan/%d%s", span, unit), fmt.Sprintf("sequence with maxspan=%d%s [a where x == 1] [b where y == 2]", span, unit))
		}
	}
	for _, runs := range []int{1, 100} {
		add(fmt.Sprintf("runs/%d", runs), fmt.Sprintf("sequence [a where x == 1] with runs=%d [b where y == 2]", runs))
	}
	for _, item := range []struct{ name, query string }{
		{"missing-with-span", `sequence with maxspan=1m [a where x == 1] ![b where y == 2] [c where z == 3]`},
		{"missing-no-span", `sequence [a where x == 1] ![b where y == 2]`},
		{"all-missing", `sequence with maxspan=1m ![a where x == 1] ![b where y == 2]`},
		{"missing-runs", `sequence with maxspan=1m [a where x == 1] ![b where y == 2] with runs=100`},
		{"sample-until", `sample [a where x == 1] [b where y == 2] until [c where z == 3]`},
		{"sample-pipe", `sample [a where x == 1] [b where y == 2] | head 1`},
		{"runs-zero", `sequence [a where x == 1] with runs=0 [b where y == 2]`},
		{"span-zero", `sequence with maxspan=0s [a where x == 1] [b where y == 2]`},
	} {
		name, query := item.name, item.query
		add("correlation-boundary/"+name, query)
	}
	for _, number := range []int{0, 999} {
		add(fmt.Sprintf("pipe/head%d", number), fmt.Sprintf("process where a == 1 | head %d", number))
		add(fmt.Sprintf("pipe/tail%d", number), fmt.Sprintf("process where a == 1 | tail %d", number))
	}
	for i, field := range stressFields {
		for _, op := range []string{"unique", "sort"} {
			add(fmt.Sprintf("pipe/%s/field%d", op, i), "process where a == 1 | "+op+" "+field)
		}
	}
	for _, item := range []struct{ name, query string }{
		{"count", ` | count`}, {"filter", ` | filter b == 2`}, {"two", ` | head 1 | filter b == 2`},
		{"three", ` | head 1 | filter b == 2 | tail 1`}, {"filter-head-filter", ` | filter b == 2 | head 1 | filter c == 3`},
		{"sequence-filter", ` | head 0 | filter not (a == 1)`},
	} {
		name, pipes := item.name, item.query
		add("pipe/"+name, "process where a == 1"+pipes)
	}
	// Deliberate byte sites include empty, first, middle and last; these spell the
	// same eight mutation families without probabilistic discovery. Byte edits may
	// create invalid UTF-8. Each output is passed unchanged through both APIs/AST.
	const base = `process where a == "x"`
	for _, site := range []int{0, len(base) / 2, len(base) - 1} {
		prefix := fmt.Sprintf("mutation/site%d", site)
		add(prefix+"/truncate", base[:site])
		for _, value := range []byte{0, 255} {
			b := []byte(base)
			b[site] = value
			add(fmt.Sprintf("%s/flip%d", prefix, value), string(b))
		}
		add(prefix+"/duplicate-empty", base[:site]+base[site:site]+base[site:])
		add(prefix+"/duplicate-span", base[:len(base)-1]+base[:len(base)-1]+base[len(base)-1:])
		add(prefix+"/delete", base[:site]+base[site+1:])
		for i, delimiter := range []string{"(", ")", "[", "]", `"`, "`", "|", "![", "'"} {
			add(fmt.Sprintf("%s/inject%d", prefix, i), base[:site]+delimiter+base[site:])
		}
		for i, token := range []string{" and ", " or ", " not ", " where ", " sequence ", " by ", " in "} {
			for _, count := range []int{1, 3} {
				add(fmt.Sprintf("%s/repeat%d/count%d", prefix, i, count), base[:site]+strings.Repeat(token, count)+base[site:])
			}
		}
		add(prefix+"/strip-quotes", strings.NewReplacer(`"`, "", "'", "", "`", "").Replace(base))
		add(prefix+"/splice", base[site:]+base[:site])
	}
	// Injection and token insertion can select len(base), unlike flip/delete.
	for i, delimiter := range []string{"(", ")", "[", "]", `"`, "`", "|", "![", "'"} {
		add(fmt.Sprintf("mutation/append/inject%d", i), base+delimiter)
	}
	for i, token := range []string{" and ", " or ", " not ", " where ", " sequence ", " by ", " in "} {
		for _, count := range []int{1, 3} {
			add(fmt.Sprintf("mutation/append/repeat%d/count%d", i, count), base+strings.Repeat(token, count))
		}
	}
	add("mutation/empty-base", "")
	return recipes
}

func TestStructuredRecipeSmoke(t *testing.T) {
	recipes := structuredRecipes()
	names := make(map[string]bool, len(recipes))
	sources := make(map[string]bool, len(recipes))
	for index, recipe := range recipes {
		if names[recipe.name] {
			t.Fatalf("duplicate recipe name %q", recipe.name)
		}
		names[recipe.name] = true
		sources[recipe.query] = true
		checkRobustQuery(t, recipe.query, fmt.Sprintf("test=TestStructuredRecipeSmoke family=%s index=%d", recipe.name, index), true)
	}
	t.Logf("recipes=%d unique_inputs=%d base_seeds=%d; finite recipe axes only, no equal discovery/semantic claim", len(recipes), len(sources), len(fuzzSeeds)+len(roundTripQueries)+len(realWorldQueries))
}
