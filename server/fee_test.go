package main

import (
	"math" // сравнение чисел
	"testing"
)

// TestMidPrice: покупка и продажа при одной середине 60 дают одну цену.
func TestMidPrice(t *testing.T) {
	const fee = 0.0004
	buy := midPrice(60/(1-fee), fee, true)   // покупка дороже середины
	sell := midPrice(60*(1-fee), fee, false) // продажа дешевле середины
	if math.Abs(buy-60) > 1e-9 || math.Abs(sell-60) > 1e-9 {
		t.Fatal(buy, sell)
	}
}
