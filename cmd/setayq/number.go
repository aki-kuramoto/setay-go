package main

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// Numbers. A Value of kindNumber always has numFloat. One that is an integer also
// has intVal, which is exact however large it is; a float64 is not beyond 2^53.

func floatValue(f float64) *Value {
	return &Value{kind: kindNumber, numFloat: f}
}

// finite refuses what setay and JSON have no notation for.
func finite(f float64) (*Value, error) {
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return nil, errors.New("the number is out of range")
	}
	return floatValue(f), nil
}

func intValue(n *big.Int) *Value {
	f, _ := new(big.Float).SetInt(n).Float64()
	return &Value{kind: kindNumber, numFloat: f, intVal: n}
}

// decimalValue converts a decimal number, as JSON and filters write it.
func decimalValue(s string) (*Value, error) {
	f, err := strconv.ParseFloat(s, 64)
	if n, ok := new(big.Int).SetString(s, 10); ok && (err == nil || errors.Is(err, strconv.ErrRange)) {
		return intValue(n), nil
	}
	if err != nil {
		return nil, err
	}
	return finite(f)
}

// setayNumber converts a number in setay notation, which adds the integer
// prefixes 0x, 0b, 0o, and 0d.
func setayNumber(s string) (*Value, error) {
	digits := strings.TrimPrefix(s, "-")
	if len(digits) > 2 && digits[0] == '0' {
		base := map[byte]int{'x': 16, 'X': 16, 'b': 2, 'B': 2, 'o': 8, 'O': 8, 'd': 10, 'D': 10}[digits[1]]
		if base != 0 {
			n, ok := new(big.Int).SetString(digits[2:], base)
			if !ok {
				return nil, fmt.Errorf("invalid number: %q", s)
			}
			if digits != s {
				n.Neg(n)
			}
			return intValue(n), nil
		}
	}
	return decimalValue(s)
}

// arithmetic applies + - * / or % to two numbers. Integers stay exact, except
// that a division yields a float unless it leaves no remainder.
func arithmetic(op string, l, r *Value) (*Value, error) {
	if l.intVal != nil && r.intVal != nil {
		a, b, res := l.intVal, r.intVal, new(big.Int)
		switch op {
		case "+":
			return intValue(res.Add(a, b)), nil
		case "-":
			return intValue(res.Sub(a, b)), nil
		case "*":
			return intValue(res.Mul(a, b)), nil
		}
		if b.Sign() == 0 {
			return nil, errors.New("division by zero")
		}
		quo, rem := res.QuoRem(a, b, new(big.Int))
		if op == "%" {
			return intValue(rem), nil
		}
		if rem.Sign() == 0 {
			return intValue(quo), nil
		}
	}

	a, b := l.numFloat, r.numFloat
	switch op {
	case "+":
		return finite(a + b)
	case "-":
		return finite(a - b)
	case "*":
		return finite(a * b)
	case "/":
		if b == 0 {
			return nil, errors.New("division by zero")
		}
		return finite(a / b)
	default: // "%"
		// Only the integer parts count.
		x, _ := big.NewFloat(a).Int(nil)
		y, _ := big.NewFloat(b).Int(nil)
		if y.Sign() == 0 {
			return nil, errors.New("division by zero")
		}
		rem, _ := new(big.Float).SetInt(x.Rem(x, y)).Float64()
		return floatValue(rem), nil
	}
}

func compareNumbers(l, r *Value) int {
	switch {
	case l.intVal != nil && r.intVal != nil:
		return l.intVal.Cmp(r.intVal)
	case l.numFloat < r.numFloat:
		return -1
	case l.numFloat > r.numFloat:
		return 1
	}
	return 0
}

func formatNumber(v *Value) string {
	if v.intVal != nil {
		return v.intVal.String()
	}
	f := v.numFloat
	if f == math.Trunc(f) && math.Abs(f) < 1e15 {
		return strconv.FormatFloat(f, 'f', 1, 64) // "1.0": still a float when read back
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

// numberKey is the same text for the same number, integer or float.
func numberKey(v *Value) string {
	if v.intVal == nil && v.numFloat == math.Trunc(v.numFloat) {
		n, _ := new(big.Float).SetFloat64(v.numFloat).Int(nil)
		return n.String()
	}
	return formatNumber(v)
}
