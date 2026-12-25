package type1

import (
	"math"
	"strconv"
	"strings"
)

const (
	maxType1BlueValues = 14
	maxType1OtherBlues = 10
	maxType1StemSnap   = 12
	maxType1StdStem    = 12
)

func parseType1PrivateHints(data []byte, font *Font) {
	tokens := type1PrivateTokens(data)
	if count := parseType1OtherSubrsCount(tokens); count > 0 {
		font.OtherSubrsCount = count
	}
	parseType1MultipleMastersPrivate(tokens, font)
	topTokens := stripPSBlendDictTokens(tokens)

	if values, ok := type1PrivateFloatArray(topTokens, "BlueValues", maxType1BlueValues); ok {
		font.BlueValues = values
	}
	if values, ok := type1PrivateFloatArray(topTokens, "OtherBlues", maxType1OtherBlues); ok {
		font.OtherBlues = values
	}
	if values, ok := type1PrivateFloatArray(topTokens, "FamilyBlues", maxType1BlueValues); ok {
		font.FamilyBlues = values
	}
	if values, ok := type1PrivateFloatArray(topTokens, "FamilyOtherBlues", maxType1OtherBlues); ok {
		font.FamilyOtherBlues = values
	}
	if values, ok := type1PrivateFloatArray(topTokens, "StdHW", maxType1StdStem); ok {
		font.StdHW = values
	}
	if values, ok := type1PrivateFloatArray(topTokens, "StdVW", maxType1StdStem); ok {
		font.StdVW = values
	}
	if values, ok := type1PrivateFloatArray(topTokens, "StemSnapH", maxType1StemSnap); ok {
		font.StemSnapH = values
	}
	if values, ok := type1PrivateFloatArray(topTokens, "StemSnapV", maxType1StemSnap); ok {
		font.StemSnapV = values
	}
	if value, ok := type1PrivateFloatScalar(topTokens, "BlueScale"); ok {
		font.BlueScale = value
		font.HasBlueScale = true
	}
	if value, ok := type1PrivateIntScalar(topTokens, "BlueShift"); ok {
		font.BlueShift = value
		font.HasBlueShift = true
	}
	if value, ok := type1PrivateIntScalar(topTokens, "BlueFuzz"); ok {
		font.BlueFuzz = value
		font.HasBlueFuzz = true
	}
	if value, ok := type1PrivateBoolScalar(topTokens, "ForceBold"); ok {
		font.ForceBold = value
		font.HasForceBold = true
	}
	if value, ok := type1PrivateIntScalar(topTokens, "LanguageGroup"); ok {
		font.LanguageGroup = value
		font.HasLanguageGroup = true
	}
}

func stripPSBlendDictTokens(tokens []Token) []Token {
	for i := 0; i+1 < len(tokens); i++ {
		if tokens[i].Type != "Name" || tokens[i].Value != "Blend" {
			continue
		}
		if tokens[i+1].Type == "DictStart" {
			depth := 1
			end := len(tokens)
			for j := i + 2; j < len(tokens); j++ {
				if tokens[j].Type == "DictStart" {
					depth++
				} else if tokens[j].Type == "DictEnd" {
					depth--
					if depth == 0 {
						end = j + 1
						break
					}
				}
			}
			out := make([]Token, 0, len(tokens)-(end-i))
			out = append(out, tokens[:i]...)
			out = append(out, tokens[end:]...)
			return out
		}
		for j := i + 1; j < len(tokens) && j < i+8; j++ {
			if tokens[j].Type == "Operator" && tokens[j].Value == "begin" {
				depth := 1
				end := len(tokens)
				for k := j + 1; k < len(tokens); k++ {
					if tokens[k].Type == "Operator" && tokens[k].Value == "begin" {
						depth++
					} else if tokens[k].Type == "Operator" && tokens[k].Value == "end" {
						depth--
						if depth == 0 {
							end = k + 1
							break
						}
					}
				}
				out := make([]Token, 0, len(tokens)-(end-i))
				out = append(out, tokens[:i]...)
				out = append(out, tokens[end:]...)
				return out
			}
		}
	}
	return tokens
}

func type1PrivateTokens(data []byte) []Token {
	var tokens []Token
	var previousRaw string
	for pos := 0; pos < len(data) && len(tokens) < maxType1Tokens; {
		raw, _, end, ok := readPSToken(data, pos)
		if !ok {
			break
		}
		if raw == "/CharStrings" {
			break
		}
		if (raw == "<" || raw == ">") && end < len(data) && data[end] == raw[0] {
			if raw == "<" {
				tokens = append(tokens, Token{Type: "DictStart", Value: "<<"})
			} else {
				tokens = append(tokens, Token{Type: "DictEnd", Value: ">>"})
			}
			pos = end + 1
			previousRaw = ""
			continue
		}
		pos = end
		tokens = append(tokens, type1PrivateToken(raw))
		if isType1DataOperator(raw) {
			length, err := strconv.Atoi(previousRaw)
			if err == nil && length >= 0 {
				if _, next, err := readType1BinaryData(data, pos, length); err == nil {
					pos = next
					previousRaw = ""
					continue
				}
			}
		}
		previousRaw = raw
	}
	return tokens
}

func type1PrivateToken(raw string) Token {
	switch raw {
	case "[", "]", "{", "}":
		return Token{Type: "Delim", Value: raw}
	}
	if strings.HasPrefix(raw, "/") {
		return Token{Type: "Name", Value: strings.TrimPrefix(raw, "/")}
	}
	if strings.HasPrefix(raw, "(") {
		return Token{Type: "String", Value: raw}
	}
	if isType1PrivateNumberToken(raw) {
		return Token{Type: "Number", Value: raw}
	}
	return Token{Type: "Operator", Value: raw}
}

func isType1PrivateNumberToken(raw string) bool {
	if raw == "" {
		return false
	}
	i := 0
	if raw[i] == '+' || raw[i] == '-' {
		i++
		if i == len(raw) {
			return false
		}
	}
	digits := 0
	for i < len(raw) && raw[i] >= '0' && raw[i] <= '9' {
		i++
		digits++
	}
	if i < len(raw) && raw[i] == '.' {
		i++
		for i < len(raw) && raw[i] >= '0' && raw[i] <= '9' {
			i++
			digits++
		}
	}
	if digits == 0 {
		return false
	}
	if i < len(raw) && (raw[i] == 'e' || raw[i] == 'E') {
		i++
		if i < len(raw) && (raw[i] == '+' || raw[i] == '-') {
			i++
		}
		expDigits := 0
		for i < len(raw) && raw[i] >= '0' && raw[i] <= '9' {
			i++
			expDigits++
		}
		if expDigits == 0 {
			return false
		}
	}
	return i == len(raw)
}

func type1PrivateFloatArray(tokens []Token, name string, maxLen int) ([]float64, bool) {
	array, ok := type1PrivateArrayTokensAfterName(tokens, name, maxLen)
	if !ok {
		return nil, false
	}
	values, err := parseFloatTokens(array, len(array))
	if err != nil {
		return nil, false
	}
	for _, value := range values {
		if !type1PrivateFiniteFloat(value) {
			return nil, false
		}
	}
	return values, true
}

func type1PrivateFloatScalar(tokens []Token, name string) (float64, bool) {
	token, ok := type1PrivateScalarTokenAfterName(tokens, name)
	if !ok {
		return 0, false
	}
	value, err := strconv.ParseFloat(token.Value, 64)
	if err != nil || !type1PrivateFiniteFloat(value) {
		return 0, false
	}
	return value, true
}

func type1PrivateIntScalar(tokens []Token, name string) (int, bool) {
	token, ok := type1PrivateScalarTokenAfterName(tokens, name)
	if !ok {
		return 0, false
	}
	if value, err := strconv.Atoi(token.Value); err == nil {
		return value, true
	}
	floatValue, err := strconv.ParseFloat(token.Value, 64)
	if err != nil || !type1PrivateFiniteFloat(floatValue) || math.Trunc(floatValue) != floatValue {
		return 0, false
	}
	value := int(floatValue)
	if float64(value) != floatValue {
		return 0, false
	}
	return value, true
}

func type1PrivateBoolScalar(tokens []Token, name string) (bool, bool) {
	token, ok := type1PrivateScalarTokenAfterName(tokens, name)
	if !ok {
		return false, false
	}
	switch strings.ToLower(token.Value) {
	case "true", "1":
		return true, true
	case "false", "0":
		return false, true
	default:
		return false, false
	}
}

func type1PrivateArrayTokensAfterName(tokens []Token, name string, maxLen int) ([]Token, bool) {
	for i := 0; i+1 < len(tokens); i++ {
		if tokens[i].Type != "Name" || tokens[i].Value != name {
			continue
		}
		open := tokens[i+1]
		if open.Type != "Delim" {
			return nil, false
		}
		closeValue := ""
		switch open.Value {
		case "[":
			closeValue = "]"
		case "{":
			closeValue = "}"
		default:
			return nil, false
		}

		depth := 1
		var out []Token
		for j := i + 2; j < len(tokens); j++ {
			token := tokens[j]
			if token.Type == "Delim" && token.Value == open.Value {
				depth++
				continue
			}
			if token.Type == "Delim" && token.Value == closeValue {
				depth--
				if depth == 0 {
					return out, true
				}
				continue
			}
			if depth == 1 {
				if maxLen > 0 && len(out) >= maxLen {
					return nil, false
				}
				out = append(out, token)
			}
		}
		return nil, false
	}
	return nil, false
}

func type1PrivateScalarTokenAfterName(tokens []Token, name string) (Token, bool) {
	for i := 0; i+1 < len(tokens); i++ {
		if tokens[i].Type != "Name" || tokens[i].Value != name {
			continue
		}
		token := tokens[i+1]
		if token.Type == "Delim" {
			return Token{}, false
		}
		return token, true
	}
	return Token{}, false
}

func type1PrivateFiniteFloat(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}
