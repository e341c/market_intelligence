package parser

import (
	"bytes"           // сравнение дискриминатора и адреса
	"crypto/sha256"   // дискриминатор события
	"encoding/base64" // данные события в логах
	"encoding/binary" // числа little-endian
	"math"            // степень десяти
	"math/big"        // декодирование base58
	"strconv"         // номер события в транзакции
	"strings"         // разбор строк лога

	"poolsvc/internal/market" // тип Swap
)

// WhirlpoolProgram - адрес программы Orca Whirlpool.
const WhirlpoolProgram = "whirLbMiicVdio4qvUfM5KAg6Ct8VwpYzGff3uctyCc"

// Смещения полей события Traded в байтах (формат borsh).
const (
	offPool   = 8   // после 8 байт дискриминатора: адрес пула, 32 байта
	offAToB   = 40  // направление, 1 байт
	offInput  = 73  // input_amount после двух sqrt_price по 16 байт
	offOutput = 81  // output_amount
	eventSize = 121 // полный размер события
)

// tradedDisc - первые 8 байт sha256("event:Traded").
var tradedDisc = func() []byte { h := sha256.Sum256([]byte("event:Traded")); return h[:8] }()

// DecodeAddress переводит адрес base58 в 32 байта; false, если адрес неверен.
func DecodeAddress(s string) ([]byte, bool) {
	const alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"
	n := new(big.Int) // адрес как большое число
	for _, r := range s {
		i := strings.IndexRune(alphabet, r)
		if i < 0 {
			return nil, false
		}
		// Очередной разряд: n = n * 58 + i.
		n.Mul(n, big.NewInt(58)).Add(n, big.NewInt(int64(i)))
	}
	b := n.Bytes()
	// Каждый ведущий символ "1" означает нулевой байт.
	zeros := len(s) - len(strings.TrimLeft(s, "1"))
	out := append(make([]byte, zeros), b...)
	return out, len(out) == 32
}

// ParseOrca достаёт из логов все свопы пула (событие Traded).
// Токен A считается базовым, токен B котируемым; decA и decB - их знаки после запятой.
func ParseOrca(logs []string, sig string, pool []byte, decA, decB int) []market.Swap {
	var stack []string // стек вызовов программ
	var out []market.Swap
	for _, line := range logs {
		f := strings.Fields(line)
		switch {
		case len(f) == 4 && f[0] == "Program" && f[2] == "invoke":
			stack = append(stack, f[1])
		case len(f) >= 3 && f[0] == "Program" && (f[2] == "success" || f[2] == "failed:"):
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case strings.HasPrefix(line, "Program data: "):
			// Событию верим, только если его записала сама программа Whirlpool.
			if len(stack) == 0 || stack[len(stack)-1] != WhirlpoolProgram {
				continue
			}
			d, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(line, "Program data: "))
			if err != nil || len(d) != eventSize || !bytes.Equal(d[:8], tradedDisc) || !bytes.Equal(d[offPool:offAToB], pool) {
				continue
			}
			in := float64(binary.LittleEndian.Uint64(d[offInput:]))      // вошло в пул
			outAmt := float64(binary.LittleEndian.Uint64(d[offOutput:])) // вышло из пула
			aToB := d[offAToB] == 1                                      // true: отдали A, получили B
			a, b := outAmt, in                                           // покупка A: A вышел, B вошёл
			if aToB {
				a, b = in, outAmt // продажа A
			}
			if a == 0 || b == 0 {
				continue
			}
			id := sig // уникальный идентификатор сделки
			if len(out) > 0 {
				id = sig + "#" + strconv.Itoa(len(out))
			}
			// qty = сырая сумма / 10^decimals.
			out = append(out, market.Swap{Signature: id, BaseQty: a / math.Pow10(decA), QuoteQty: b / math.Pow10(decB), IsBuy: !aToB})
		}
	}
	return out
}
