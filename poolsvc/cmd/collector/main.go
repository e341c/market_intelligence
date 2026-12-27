// Команда collector: сбор сделок пула и их раздача.
package main

import (
	"context"   // остановка по сигналу
	"flag"      // параметр -config
	"log"       // сообщения
	"net/http"  // сервер
	"os"        // сигнал Interrupt
	"os/signal" // подписка на сигналы
	"syscall"   // SIGTERM
	"time"      // таймаут заголовков

	"poolsvc/internal/api"       // HTTP/WS
	"poolsvc/internal/collector" // сбор
	"poolsvc/internal/config"    // настройки
	"poolsvc/internal/market"    // комиссия пула
	"poolsvc/internal/rpc"       // RPC
	"poolsvc/internal/store"     // диск
)

// main связывает части сервиса и запускает их.
func main() {
	path := flag.String("config", "config.json", "файл настроек")
	flag.Parse()
	cfg, err := config.Load(*path)
	if err != nil {
		log.Fatal(err)
	}
	market.PoolFee = cfg.PoolFee // комиссия нужна для расчёта цен
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		log.Fatal(err)
	}
	hub := api.NewHub()
	col, err := collector.New(cfg, rpc.New(cfg.RPCHTTP, cfg.RequestsPerS), st, hub.Publish)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	done := make(chan struct{}) // сборщик завершил работу
	if cfg.Source == "logs" {
		msgs := make(chan rpc.LogMsg, 1024) // очередь уведомлений
		go rpc.SubscribeLogs(ctx, cfg.RPCWS, cfg.Pool, msgs)
		go func() {
			defer close(done)
			if err := col.RunLogs(ctx, msgs); err != nil {
				log.Println("сбор остановлен:", err)
				stop() // без сбора сервер не нужен
			}
		}()
	} else {
		notify := make(chan struct{}, 1) // "есть новые транзакции"
		go rpc.Watch(ctx, cfg.RPCWS, cfg.Pool, notify)
		go func() { col.Run(ctx, notify); close(done) }()
	}
	log.Println("режим:", cfg.Source)

	srv := &http.Server{Addr: cfg.Listen, Handler: api.Handler(hub, col), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	log.Println("слушаю", cfg.Listen)
	if err := srv.ListenAndServe(); err != http.ErrServerClosed {
		log.Fatal(err)
	}
	<-done
}
