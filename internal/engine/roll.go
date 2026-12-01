package engine

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

var rollRe = regexp.MustCompile(`(?i)^/roll\s+(\d+)d(\d+)(?:\s*([<>])\s*(\d+))?$`)

func isRoll(text string) bool {
	t := strings.ToLower(strings.TrimSpace(text))
	return t == "/roll" || strings.HasPrefix(t, "/roll ")
}

// Roll разбирает команду из чата. «>» считает грани не меньше порога, «<» — не больше.
// face возвращает грань от 1 до sides.
func Roll(text string, face func(sides int) (int, error)) (string, string) {
	g := rollRe.FindStringSubmatch(strings.TrimSpace(text))
	if g == nil {
		return "", "Формат: /roll 6d6, /roll 6d6>5 или /roll 6d6<2"
	}
	n, _ := strconv.Atoi(g[1])
	sides, _ := strconv.Atoi(g[2])
	if n < 1 || n > 100 {
		return "", "Кубиков должно быть от 1 до 100"
	}
	if sides < 2 || sides > 100 {
		return "", "Граней должно быть от 2 до 100"
	}
	parts := make([]string, n)
	sum, ok := 0, 0
	for i := range parts {
		v, err := face(sides)
		if err != nil {
			return "", "Не удалось бросить кубики"
		}
		if v < 1 {
			v = 1
		}
		if v > sides {
			v = sides
		}
		parts[i] = strconv.Itoa(v)
		sum += v
		if (g[3] == ">" && v >= atoi(g[4])) || (g[3] == "<" && v <= atoi(g[4])) {
			ok++
		}
	}
	result := "сумма " + strconv.Itoa(sum)
	if g[3] != "" {
		result = "успехов " + strconv.Itoa(ok)
	}
	return fmt.Sprintf("%dd%d%s%s: %s → %s", n, sides, g[3], g[4], strings.Join(parts, ", "), result), ""
}

func cryptoFace(sides int) (int, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(int64(sides)))
	if err != nil {
		return 0, err
	}
	return int(n.Int64()) + 1, nil
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}
