// Package shop is a small application wired with distage. It takes orders, charges for them and
// stores them, and it can be assembled in several ways:
//
//	repo   prod | dummy        orders in files, or in memory
//	world  real | mock         payments over HTTP, or recorded in memory
//	scene  managed | provided  the data directory is created and removed by the application,
//	                           or given to it
//
// The constructors in this file know nothing about dependency injection. module.go says how they
// fit together under each choice.
package shop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Order is what a customer buys.
type Order struct {
	ID       string
	Customer string
	Amount   int
}

// ---- storage ----

// OrderRepository stores orders.
type OrderRepository interface {
	Save(ctx context.Context, o Order) error
	Find(ctx context.Context, id string) (Order, bool, error)
}

// MemoryRepository keeps orders in memory.
type MemoryRepository struct {
	mu     sync.Mutex
	orders map[string]Order
}

func NewMemoryRepository() *MemoryRepository {
	return &MemoryRepository{orders: map[string]Order{}}
}

func (r *MemoryRepository) Save(_ context.Context, o Order) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.orders[o.ID] = o
	return nil
}

func (r *MemoryRepository) Find(_ context.Context, id string) (Order, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	o, ok := r.orders[id]
	return o, ok, nil
}

// DataDir is the directory in which the file repository keeps its orders.
type DataDir string

// NewTempDataDir creates a directory for the lifetime of the application and removes it afterwards.
func NewTempDataDir(log *slog.Logger) (DataDir, func() error, error) {
	dir, err := os.MkdirTemp("", "shop-orders-")
	if err != nil {
		return "", nil, err
	}
	log.Info("data directory created", "dir", dir)
	return DataDir(dir), func() error {
		log.Info("data directory removed", "dir", dir)
		return os.RemoveAll(dir)
	}, nil
}

// ExistingDataDir uses a directory that somebody else maintains.
func ExistingDataDir(path string) (DataDir, error) {
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return "", fmt.Errorf("the data directory %q is not a directory: %v", path, err)
	}
	return DataDir(path), nil
}

// FileRepository keeps every order in a file of its own.
type FileRepository struct{ dir DataDir }

func NewFileRepository(dir DataDir) *FileRepository { return &FileRepository{dir: dir} }

func (r *FileRepository) path(id string) string {
	return filepath.Join(string(r.dir), url.PathEscape(id)+".json")
}

func (r *FileRepository) Save(_ context.Context, o Order) error {
	data, err := json.Marshal(o)
	if err != nil {
		return err
	}
	return os.WriteFile(r.path(o.ID), data, 0o600)
}

func (r *FileRepository) Find(_ context.Context, id string) (Order, bool, error) {
	data, err := os.ReadFile(r.path(id))
	if errors.Is(err, os.ErrNotExist) {
		return Order{}, false, nil
	}
	if err != nil {
		return Order{}, false, err
	}
	var o Order
	return o, true, json.Unmarshal(data, &o)
}

// ---- payments ----

// PaymentGateway charges customers.
type PaymentGateway interface {
	// Charge returns the identifier of the payment.
	Charge(ctx context.Context, customer string, amount int) (string, error)
}

// HTTPGatewayParams names what the HTTP gateway needs. The tags tell distage which of the string
// components is meant; the struct does not depend on distage.
type HTTPGatewayParams struct {
	URL    string `di:"payments-url"`
	Client *http.Client
}

// HTTPGateway charges through a payment service.
type HTTPGateway struct{ p HTTPGatewayParams }

func NewHTTPGateway(p HTTPGatewayParams) *HTTPGateway { return &HTTPGateway{p: p} }

func (g *HTTPGateway) Charge(ctx context.Context, customer string, amount int) (string, error) {
	form := url.Values{"customer": {customer}, "amount": {fmt.Sprint(amount)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.p.URL+"/charge", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := g.p.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the payment service answered %s: %s", resp.Status, body)
	}
	return strings.TrimSpace(string(body)), nil
}

// Ping tells whether the payment service answers.
func (g *HTTPGateway) Ping(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.p.URL+"/health", nil)
	if err != nil {
		return err
	}
	resp, err := g.p.Client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the payment service answered %s", resp.Status)
	}
	return nil
}

// RecordingGateway charges nobody and remembers what it was asked to charge.
type RecordingGateway struct {
	mu      sync.Mutex
	Charges []string
}

func NewRecordingGateway() *RecordingGateway { return &RecordingGateway{} }

func (g *RecordingGateway) Charge(_ context.Context, customer string, amount int) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.Charges = append(g.Charges, fmt.Sprintf("%s:%d", customer, amount))
	return fmt.Sprintf("recorded-%d", len(g.Charges)), nil
}

// ---- time ----

// Clock tells the time.
type Clock interface{ Now() time.Time }

type SystemClock struct{}

func (SystemClock) Now() time.Time { return time.Now() }

// FixedClock always tells the same time.
type FixedClock time.Time

func (c FixedClock) Now() time.Time { return time.Time(c) }

// ---- the service ----

// Receipt is what the customer gets.
type Receipt struct {
	Order     Order
	PaymentID string
	At        time.Time
}

func (r Receipt) String() string {
	return fmt.Sprintf("order %s for %s: %d paid (%s) at %s", r.Order.ID, r.Order.Customer, r.Order.Amount, r.PaymentID, r.At.UTC().Format(time.RFC3339))
}

// NewReceipt makes a receipt. The clock is a dependency; the order and the payment are known only
// when a receipt is made.
func NewReceipt(clock Clock, order Order, paymentID string) Receipt {
	return Receipt{Order: order, PaymentID: paymentID, At: clock.Now()}
}

// ReceiptPrinter makes receipts. distage builds it from NewReceipt: assisted injection.
type ReceiptPrinter func(order Order, paymentID string) Receipt

// OrderService takes orders.
type OrderService struct {
	repo    OrderRepository
	gateway PaymentGateway
	receipt ReceiptPrinter
}

func NewOrderService(repo OrderRepository, gateway PaymentGateway, receipt ReceiptPrinter) *OrderService {
	return &OrderService{repo: repo, gateway: gateway, receipt: receipt}
}

func (s *OrderService) Place(ctx context.Context, o Order) (Receipt, error) {
	if _, exists, err := s.repo.Find(ctx, o.ID); err != nil || exists {
		return Receipt{}, errors.Join(err, fmt.Errorf("order %s exists already: %v", o.ID, exists))
	}
	paymentID, err := s.gateway.Charge(ctx, o.Customer, o.Amount)
	if err != nil {
		return Receipt{}, fmt.Errorf("order %s: %w", o.ID, err)
	}
	if err := s.repo.Save(ctx, o); err != nil {
		return Receipt{}, err
	}
	return s.receipt(o, paymentID), nil
}

// ---- health ----

// HealthCheck tells whether a part of the application works.
type HealthCheck struct {
	Name  string
	Check func(ctx context.Context) error
}

func RepositoryCheck(repo OrderRepository) HealthCheck {
	return HealthCheck{Name: "repository", Check: func(ctx context.Context) error {
		_, _, err := repo.Find(ctx, "health-check")
		return err
	}}
}

func DataDirCheck(dir DataDir) HealthCheck {
	return HealthCheck{Name: "data directory", Check: func(context.Context) error {
		_, err := os.Stat(string(dir))
		return err
	}}
}

func PaymentsCheck(g *HTTPGateway) HealthCheck {
	return HealthCheck{Name: "payments", Check: g.Ping}
}

// ---- requests ----

// Request is one request to place an order.
type Request struct {
	ID    string
	Order Order
}

// RequestLog is the logger of one request.
type RequestLog struct{ *slog.Logger }

func NewRequestLog(log *slog.Logger, req Request) RequestLog {
	return RequestLog{log.With("request", req.ID)}
}

// OrderHandler handles one request. A new one is made for every request, with that request and
// its logger; the service behind it is shared.
type OrderHandler struct {
	req     Request
	log     RequestLog
	service *OrderService
}

func NewOrderHandler(req Request, log RequestLog, service *OrderService) *OrderHandler {
	return &OrderHandler{req: req, log: log, service: service}
}

func (h *OrderHandler) Handle(ctx context.Context) (Receipt, error) {
	receipt, err := h.service.Place(ctx, h.req.Order)
	if err != nil {
		h.log.Error("order refused", "order", h.req.Order.ID, "error", err.Error())
		return Receipt{}, err
	}
	h.log.Info("order placed", "order", h.req.Order.ID, "payment", receipt.PaymentID)
	return receipt, nil
}
