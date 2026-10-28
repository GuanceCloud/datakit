package exporter

import (
	"context"
	"errors"

	"github.com/GuanceCloud/cliutils/point"
)

// ErrBadPayload marks only a 400/413 rejection: replaying these bytes cannot
// restore delivery. Authentication and temporary service failures remain retryable.
var ErrBadPayload = errors.New("encoded payload rejected")

type EncodedPoints struct {
	Payload []byte
	Points  int
}

// EncodePoints transfers no ownership and changes no fields or protobuf encoding.
func EncodePoints(pts []*point.Point) ([]EncodedPoints, error) {
	var result []EncodedPoints
	m := &marshaler{}
	for start := 0; start < len(pts); {
		payload, count, err := m.marshalBatch(pts[start:], maxBatchBytes)
		end := start + count
		if err != nil {
			return nil, err
		}
		result = append(result, EncodedPoints{Payload: payload, Points: count})
		start = end
	}
	return result, nil
}

// EncodeForInput applies the same explicit sampling policy as FeedPoint once,
// before a queued payload is prepared. Retries must never sample it again.
func EncodeForInput(name string, cat point.Category, pts []*point.Point) ([]EncodedPoints, error) {
	ePtsVec.WithLabelValues(name, cat.String()).Add(float64(len(pts)))
	if globalSender != nil && globalSender.sampling != nil {
		pts = globalSender.sampling.sampling(cat.String(), pts)
	}
	return EncodePoints(pts)
}

// PostEncoded is synchronous: collectors retain the payload until this
// returns success. It uses the existing URL, input query and protobuf headers.
func PostEncoded(ctx context.Context, name string, cat point.Category, payload []byte, points int) error {
	url, err := globalSender.buildRequestURL(name, cat)
	if err != nil {
		return err
	}
	ObserveSenderBatch(points, len(payload))
	_, err = globalSender.postData(ctx, payload, point.Protobuf, url)
	return err
}

// EncodePointStream bounds unencoded object lifetime to one batch. The consumer
// owns each immutable payload and may apply its byte budget immediately.
func EncodePointStream(name string, cat point.Category, produce func(func(*point.Point) error) error, consume func(EncodedPoints) error) error {
	batch := make([]*point.Point, 0, maxPtSendCount)
	defer func() { clearPointSlice(batch) }()
	m := &marshaler{}
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		original := batch
		defer clearPointSlice(original)
		ePtsVec.WithLabelValues(name, cat.String()).Add(float64(len(batch)))
		if globalSender != nil && globalSender.sampling != nil {
			batch = globalSender.sampling.sampling(cat.String(), batch)
		}
		defer func() { clearPointSlice(batch); batch = batch[:0] }()
		for start := 0; start < len(batch); {
			payload, count, err := m.marshalBatch(batch[start:], maxBatchBytes)
			if err != nil {
				return err
			}
			if err := consume(EncodedPoints{Payload: payload, Points: count}); err != nil {
				return err
			}
			start += count
		}
		return nil
	}
	if err := produce(func(pt *point.Point) error {
		if pt == nil {
			return nil
		}
		batch = append(batch, pt)
		if len(batch) == maxPtSendCount {
			return flush()
		}
		return nil
	}); err != nil {
		return err
	}
	return flush()
}
