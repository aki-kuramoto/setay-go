package main

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"
)

// builtinArity lists every builtin with the fewest and most arguments it takes.
var builtinArity = map[string][2]int{
	"add": {0, 0}, "all": {0, 1}, "any": {0, 1}, "ascii_downcase": {0, 0}, "ascii_upcase": {0, 0},
	"debug": {0, 0}, "empty": {0, 0}, "endswith": {1, 1}, "env": {0, 0}, "error": {0, 1},
	"first": {0, 1}, "flatten": {0, 1}, "from_entries": {0, 0}, "fromjson": {0, 0},
	"group_by": {1, 1}, "has": {1, 1}, "join": {1, 1}, "keys": {0, 0}, "keys_unsorted": {0, 0},
	"last": {0, 1}, "length": {0, 0}, "ltrimstr": {1, 1}, "map": {1, 1}, "max": {0, 0},
	"max_by": {1, 1}, "min": {0, 0}, "min_by": {1, 1}, "range": {1, 3}, "recurse": {0, 1},
	"reverse": {0, 0}, "rtrimstr": {1, 1}, "select": {1, 1}, "sort": {0, 0}, "sort_by": {1, 1},
	"split": {1, 1}, "startswith": {1, 1}, "to_entries": {0, 0}, "tojson": {0, 0},
	"tonumber": {0, 0}, "tostring": {0, 0}, "type": {0, 0}, "unique": {0, 0}, "values": {0, 0},
	"with_entries": {1, 1},
}

// checkBuiltin refuses a call that cannot be meant: passing the input through, or
// leaving arguments out of account, would look like a result.
func checkBuiltin(name string, args int) error {
	arity, ok := builtinArity[name]
	switch {
	case !ok:
		return fmt.Errorf("unknown function %q (a field is written .%s)", name, name)
	case args < arity[0]:
		return fmt.Errorf("%s requires an argument", name)
	case args > arity[1]:
		return fmt.Errorf("%s takes at most %d argument(s), got %d", name, arity[1], args)
	}
	return nil
}

// stringArg evaluates a builtin's only argument, which must be a string. ok is
// false if it yields nothing.
func stringArg(f *filter, input *Value, ctx evalContext) (s string, ok bool, err error) {
	args, err := evalFilter(f.builtinArgs[0], input, ctx)
	if err != nil || len(args) == 0 {
		return "", false, err
	}
	if args[0].kind != kindString {
		return "", false, fmt.Errorf("%s requires a string argument, got %s", f.builtinName, args[0].typeName())
	}
	return args[0].strVal, true, nil
}

// scalarText is the text of a value where one is needed, as a key or in join.
func scalarText(v *Value) (string, error) {
	switch v.kind {
	case kindString:
		return v.strVal, nil
	case kindNumber, kindBool, kindNull:
		return valueToSetayString(v), nil
	}
	return "", fmt.Errorf("cannot use %s as text", v.typeName())
}

// sortKey evaluates f for one item. All of its outputs count, so that
// sort_by(.a, .b) orders by .a and then by .b.
func sortKey(f *filter, item *Value, ctx evalContext) (*Value, error) {
	ks, err := evalFilter(f, item, ctx)
	if err != nil {
		return nil, err
	}
	return &Value{kind: kindArray, arrVal: ks}, nil
}

func sortKeys(f *filter, items []*Value, ctx evalContext) ([]*Value, error) {
	keys := make([]*Value, len(items))
	for i, item := range items {
		var err error
		if keys[i], err = sortKey(f, item, ctx); err != nil {
			return nil, err
		}
	}
	return keys, nil
}

// sortedByKeys returns items in the order of their keys, keeping equal ones in order.
func sortedByKeys(items, keys []*Value) []*Value {
	order := make([]int, len(items))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool { return compareValues(keys[order[i]], keys[order[j]]) < 0 })
	sorted := make([]*Value, len(items))
	for i, n := range order {
		sorted[i] = items[n]
	}
	return sorted
}

// evalRange implements range(to), range(from; to), and range(from; to; step).
func evalRange(f *filter, input *Value, ctx evalContext) ([]*Value, error) {
	var nums []*Value
	for _, arg := range f.builtinArgs {
		rs, err := evalFilter(arg, input, ctx)
		if err != nil || len(rs) == 0 {
			return nil, err
		}
		if rs[0].kind != kindNumber {
			return nil, fmt.Errorf("range requires numbers, got %s", rs[0].typeName())
		}
		nums = append(nums, rs[0])
	}
	from, to, step := intValue(big.NewInt(0)), nums[0], intValue(big.NewInt(1))
	if len(nums) > 1 {
		from, to = nums[0], nums[1]
	}
	if len(nums) > 2 {
		step = nums[2]
	}
	if step.numFloat == 0 {
		return nil, errors.New("range requires a step other than 0")
	}
	up := step.numFloat > 0
	inRange := func(v *Value) bool {
		cmp := compareNumbers(v, to)
		return up && cmp < 0 || !up && cmp > 0
	}

	var out []*Value
	if from.intVal != nil && step.intVal != nil {
		for v := from; inRange(v); v = intValue(new(big.Int).Add(v.intVal, step.intVal)) {
			out = append(out, v)
		}
		return out, nil
	}
	for i := 0; ; i++ {
		v := floatValue(from.numFloat + float64(i)*step.numFloat)
		if !inRange(v) {
			return out, nil
		}
		if v.numFloat+step.numFloat == v.numFloat || math.IsInf(v.numFloat, 0) {
			return nil, errors.New("range: the step is too small to make a difference")
		}
		out = append(out, v)
	}
}

// evalObjectConstruct implements {key: value, ...}.
func evalObjectConstruct(f *filter, input *Value, ctx evalContext) ([]*Value, error) {
	results := []*Value{{kind: kindDict, dictVals: make(map[string]*Value)}}
	for _, of := range f.objFields {
		keys := []*Value{{kind: kindString, strVal: of.key}}
		if of.keyExpr != nil {
			var err error
			if keys, err = evalFilter(of.keyExpr, input, ctx); err != nil {
				return nil, err
			}
			if len(keys) == 0 {
				continue
			}
		}
		for _, key := range keys {
			if key.kind != kindString {
				return nil, fmt.Errorf("an object key must be a string, got %s", key.typeName())
			}
		}
		vals, err := evalFilter(of.valueExp, input, ctx)
		if err != nil {
			return nil, err
		}
		if len(vals) == 0 {
			vals = []*Value{{kind: kindNull}}
		}

		// Several keys or values yield one object for each combination.
		var next []*Value
		for _, val := range vals {
			for _, key := range keys {
				for _, object := range results {
					if len(keys)*len(vals) > 1 {
						object = object.copyDict()
					}
					object.setEntry(key.strVal, key.written, val)
					next = append(next, object)
				}
			}
		}
		results = next
	}
	return results, nil
}
