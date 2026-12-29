package source

// JSONWithinLimit checks provider arrays before decoding them into large
// structs. Budget nested arrays separately and allow up to 64 object
// fields per budgeted element. The normal decoder still validates syntax.
// Skip strings without allocating a token or a copy of each field.
func JSONWithinLimit(body []byte, limit int) bool {
	fields := limit * 64
	nested, depth := 4*limit, 0
	var arrays []bool
	value := false
	for i := 0; i < len(body); i++ {
		c := body[i]
		switch c {
		case ' ', '\t', '\r', '\n':
			continue
		case ']', '}':
			if len(arrays) == 0 {
				return false
			}
			if arrays[len(arrays)-1] {
				depth--
			}
			arrays = arrays[:len(arrays)-1]
			value = false
			continue
		case ',':
			value = len(arrays) > 0 && arrays[len(arrays)-1]
			continue
		case ':':
			fields--
			if fields < 0 {
				return false
			}
			continue
		}
		if value {
			if depth > 1 {
				nested--
			} else {
				limit--
			}
			if limit < 0 || nested < 0 {
				return false
			}
			value = false
		}
		switch c {
		case '[', '{':
			if len(arrays) >= 10000 {
				return false
			}
			value = c == '['
			if value {
				depth++
			}
			arrays = append(arrays, value)
		case '"':
			for i++; i < len(body); i++ {
				if body[i] == '"' {
					break
				}
				if body[i] == '\\' {
					i++
				}
			}
		}
	}
	return true
}
