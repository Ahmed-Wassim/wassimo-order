package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ahmed-wassim/wassimo-order/internal/clients/payment"
	domorder "github.com/ahmed-wassim/wassimo-order/internal/domain/order"
	storeorder "github.com/ahmed-wassim/wassimo-order/internal/store/order"
)

type paymentGateway interface {
	Options(ctx context.Context, currency string) (payment.OptionsResponse, error)
	CreatePayment(ctx context.Context, idemKey string, req payment.CreatePaymentRequest) (payment.PaymentModel, error)
	Charge(ctx context.Context, paymentID string) (payment.ChargeResponse, error)
	GetPayment(ctx context.Context, paymentID string) (payment.PaymentModel, error)
	Resolve(ctx context.Context, paymentID string) (payment.PaymentModel, error)
	RequestRefund(ctx context.Context, paymentID string, amountMinor int64, reason string) (payment.RefundModel, error)
	ResolveRefund(ctx context.Context, paymentID, refundID string) (payment.RefundModel, error)
}

var ErrChargeUncertain = errors.New("payment charge outcome is uncertain")

type PayResult struct {
	PaymentID   string
	RedirectURL *string
	Status      domorder.PaymentStatus
	Created     bool
}

type PaymentService struct {
	api    paymentGateway
	orders *storeorder.Store
}

func NewPaymentService(api *payment.Client, orders *storeorder.Store) *PaymentService {
	return &PaymentService{api: api, orders: orders}
}

func (w *PaymentService) Options(ctx context.Context, currency string) (payment.OptionsResponse, error) {
	return w.api.Options(ctx, currency)
}

func (w *PaymentService) GetPayment(ctx context.Context, paymentID string) (payment.PaymentModel, error) {
	return w.api.GetPayment(ctx, paymentID)
}

func (w *PaymentService) Resolve(ctx context.Context, paymentID string) (payment.PaymentModel, error) {
	return w.api.Resolve(ctx, paymentID)
}

func (w *PaymentService) RequestRefund(ctx context.Context, paymentID string, amountMinor int64, reason string) (payment.RefundModel, error) {
	return w.api.RequestRefund(ctx, paymentID, amountMinor, reason)
}

func (w *PaymentService) ResolveRefund(ctx context.Context, paymentID, refundID string) (payment.RefundModel, error) {
	return w.api.ResolveRefund(ctx, paymentID, refundID)
}

func (w *PaymentService) Pay(ctx context.Context, userID, orderID int64, in payment.CreatePaymentRequest) (PayResult, error) {
	hash, err := paymentRequestHash(in)
	if err != nil {
		return PayResult{}, err
	}
	attempt, err := w.orders.PreparePaymentAttempt(ctx, userID, orderID, hash)
	if err != nil {
		return PayResult{}, err
	}

	var current payment.PaymentModel
	if attempt.PaymentID != nil {
		current, err = w.api.GetPayment(ctx, *attempt.PaymentID)
		if err != nil {
			return PayResult{}, err
		}
		if current.Status == domorder.PaymentFailed || current.Status == domorder.PaymentExpired {
			if attempt, err = w.retryAttempt(ctx, userID, orderID, attempt.ID, current.Status, hash); err != nil {
				return PayResult{}, err
			}
		} else if attempt.RequestHash != hash {
			return PayResult{}, domorder.ErrPaymentAttemptConflict
		}
	} else if attempt.RequestHash != hash {
		return PayResult{}, domorder.ErrPaymentAttemptConflict
	}

	if attempt.PaymentID == nil {
		current, err = w.create(ctx, userID, orderID, attempt, in)
		if err != nil {
			return PayResult{}, err
		}
	}

	current = w.resolveProcessing(ctx, current)
	if current.Status == domorder.PaymentSucceeded || current.Status == domorder.PaymentProcessing {
		if err := w.orders.UpdatePaymentAttemptStatus(ctx, attempt.ID, current.Status); err != nil {
			return PayResult{}, err
		}
		return PayResult{PaymentID: current.ID, Status: current.Status}, nil
	}
	if current.Status != domorder.PaymentCreated {
		if err := w.orders.UpdatePaymentAttemptStatus(ctx, attempt.ID, domorder.PaymentUnknown); err != nil {
			return PayResult{}, err
		}
		return PayResult{PaymentID: current.ID, Status: current.Status}, nil
	}

	charge, err := w.api.Charge(ctx, current.ID)
	if err == nil {
		if err := w.orders.UpdatePaymentAttemptStatus(ctx, attempt.ID, domorder.PaymentCreated); err != nil {
			return PayResult{}, err
		}
		return PayResult{PaymentID: current.ID, RedirectURL: charge.RedirectURL, Status: domorder.PaymentCreated, Created: true}, nil
	}

	latest, getErr := w.api.GetPayment(ctx, current.ID)
	if getErr == nil && latest.Status == domorder.PaymentProcessing {
		latest = w.resolveProcessing(ctx, latest)
	}
	localStatus := domorder.PaymentUnknown
	if getErr == nil {
		switch latest.Status {
		case domorder.PaymentFailed, domorder.PaymentExpired, domorder.PaymentProcessing,
			domorder.PaymentSucceeded, domorder.PaymentCreated:
			localStatus = latest.Status
		}
	}
	if err := w.orders.UpdatePaymentAttemptStatus(ctx, attempt.ID, localStatus); err != nil {
		return PayResult{}, err
	}
	return PayResult{PaymentID: current.ID, Status: latest.Status}, fmt.Errorf("%w: %v", ErrChargeUncertain, err)
}

func (w *PaymentService) retryAttempt(ctx context.Context, userID, orderID, attemptID int64,
	status domorder.PaymentStatus, hash string) (*domorder.PaymentAttempt, error) {
	if err := w.orders.UpdatePaymentAttemptStatus(ctx, attemptID, status); err != nil {
		return nil, err
	}
	return w.orders.PreparePaymentAttempt(ctx, userID, orderID, hash)
}

func (w *PaymentService) resolveProcessing(ctx context.Context, current payment.PaymentModel) payment.PaymentModel {
	if current.Status != domorder.PaymentProcessing {
		return current
	}
	if resolved, err := w.api.Resolve(ctx, current.ID); err == nil {
		return resolved
	}
	return current
}

func (w *PaymentService) create(ctx context.Context, userID, orderID int64,
	attempt *domorder.PaymentAttempt, in payment.CreatePaymentRequest) (payment.PaymentModel, error) {
	in.Reference = attempt.Reference
	created, err := w.api.CreatePayment(ctx, attempt.IdempotencyKey, in)
	if err != nil {
		var statusErr interface{ HTTPStatus() int }
		if errors.As(err, &statusErr) && statusErr.HTTPStatus() >= 400 && statusErr.HTTPStatus() < 500 {
			if updateErr := w.orders.UpdatePaymentAttemptStatus(ctx, attempt.ID, domorder.PaymentFailed); updateErr != nil {
				return payment.PaymentModel{}, updateErr
			}
		}
		return payment.PaymentModel{}, err
	}
	if created.ID == "" {
		return payment.PaymentModel{}, fmt.Errorf("payment service returned an empty payment id")
	}
	if err := w.orders.LinkPaymentAttempt(ctx, userID, orderID, attempt.ID, created.ID); err != nil {
		return payment.PaymentModel{}, err
	}
	return created, nil
}

func paymentRequestHash(in payment.CreatePaymentRequest) (string, error) {
	in.Reference = ""
	b, err := json.Marshal(in)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}
