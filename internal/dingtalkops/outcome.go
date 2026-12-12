package dingtalkops

import "errors"

// Unknown means a request might already have produced an external effect.
// Only explicit rejections permit retry or a different transport.
type DeliveryError struct {
	Message   string
	Unknown   bool
	Retryable bool
}

func (e *DeliveryError) Error() string     { return e.Message }
func UnknownDelivery(message string) error { return &DeliveryError{Message: message, Unknown: true} }
func RejectedDelivery(message string, retryable bool) error {
	return &DeliveryError{Message: message, Retryable: retryable}
}
func IsUnknown(err error) bool  { var e *DeliveryError; return errors.As(err, &e) && e.Unknown }
func IsRejected(err error) bool { var e *DeliveryError; return errors.As(err, &e) && !e.Unknown }
