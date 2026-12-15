package transport

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/featheragent/featheragent/internal/client"
)

const historyChunkBytes = 4 << 20
const maxHistoryRecordJSONBytes = 64 << 20

type historyChunk struct {
	Data         []byte
	Size         int
	TotalRecords int
	Digest       string
}

func (s *Server) historyChunk(ctx context.Context, a arguments) (historyChunk, error) {
	paged, ok := s.API.(client.PagedHistoryAPI)
	if !ok {
		return historyChunk{}, errors.New("paged history unavailable")
	}

	page, err := paged.HistoryPage(ctx, a.Session, a.Offset, 1)
	if err != nil {
		return historyChunk{}, err
	}
	if len(page.Records) != 1 || page.Offset != a.Offset {
		return historyChunk{}, errors.New("history record unavailable")
	}

	data, err := json.Marshal(page.Records[0])
	if err != nil {
		return historyChunk{}, err
	}
	if len(data) > maxHistoryRecordJSONBytes {
		return historyChunk{}, errors.New("encoded record exceeds reconstruction limit")
	}
	if a.After >= uint64(len(data)) {
		return historyChunk{}, errors.New("invalid chunk offset")
	}

	start := int(a.After)
	end := min(start+historyChunkBytes, len(data))

	return historyChunk{
		Data:         data[start:end],
		Size:         len(data),
		TotalRecords: page.Total,
		Digest:       fmt.Sprintf("%x", sha256.Sum256(data)),
	}, nil
}

func (n *NetworkClient) readHistoryRecord(ctx context.Context, id string, offset int) (client.HistoryPage, error) {
	var data []byte
	var digest string
	var size, total int

	for {
		var chunk historyChunk
		err := n.call(ctx, "history_chunk", rpcArgs{
			Session: id,
			Offset:  offset,
			After:   uint64(len(data)),
		}, &chunk)
		if err != nil {
			return client.HistoryPage{}, err
		}

		if chunk.Size <= 0 || chunk.Size > maxHistoryRecordJSONBytes {
			return client.HistoryPage{}, errors.New("invalid record size")
		}
		if len(data) == 0 {
			size, total, digest = chunk.Size, chunk.TotalRecords, chunk.Digest
			data = make([]byte, 0, size)
		}
		if chunk.Size != size || chunk.Digest != digest {
			return client.HistoryPage{}, errors.New("record changed during retrieval")
		}
		if len(chunk.Data) == 0 || len(chunk.Data) > historyChunkBytes ||
			len(chunk.Data) > size-len(data) {
			return client.HistoryPage{}, errors.New("invalid history chunk")
		}

		data = append(data, chunk.Data...)
		if len(data) == size {
			break
		}
	}

	if fmt.Sprintf("%x", sha256.Sum256(data)) != digest {
		return client.HistoryPage{}, errors.New("history record checksum mismatch")
	}

	var record client.HistoryRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return client.HistoryPage{}, err
	}

	return client.HistoryPage{
		Records: []client.HistoryRecord{record},
		Offset:  offset,
		Total:   total,
		HasMore: offset+1 < total,
	}, nil
}

func (n *NetworkClient) boundedHistoryPage(ctx context.Context, id string, offset, limit int, backwards bool) (client.HistoryPage, error) {
	op := "history_page"
	if backwards {
		op = "history_page_before"
	}

	for {
		var page client.HistoryPage
		err := n.call(ctx, op, rpcArgs{
			Session: id,
			Offset:  offset,
			Limit:   limit,
		}, &page)

		if !errors.Is(err, ErrResponseTooLarge) {
			return page, err
		}

		if limit > 1 {
			limit = max(1, limit/2)
			continue
		}

		if backwards {
			offset--
		}
		return n.readHistoryRecord(ctx, id, offset)
	}
}
