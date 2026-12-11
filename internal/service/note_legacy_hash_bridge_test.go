package service

import (
	"context"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	domainmocks "github.com/haierkeys/fast-note-sync-service/internal/domain/mocks"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestNoteUpdateCheck_LegacyCodepointHashRealignsWithoutUpload(t *testing.T) {
	body := "测试标题 🚀\n正文内容 🎉\n"
	canonical := util.EncodeHash32(body)
	legacy := util.EncodeHash32Codepoint(body)
	require.NotEqual(t, canonical, legacy)

	note := &domain.Note{
		ID:          101,
		VaultID:     1,
		Path:        "emoji.md",
		PathHash:    "ph",
		Action:      domain.NoteActionCreate,
		Content:     body,
		ContentHash: legacy,
		Ctime:       900,
		Mtime:       1000,
	}

	repo := new(domainmocks.MockNoteRepository)
	repo.On("GetAllByPathHashAndPath", mock.Anything, "ph", "emoji.md", int64(1), int64(1)).
		Return(note, nil)
	repo.On("UpdateContentHashIfCurrent", mock.Anything, int64(101), int64(1), legacy, canonical).
		Return(true, nil)

	svc := NewNoteService(nil, repo, nil, nil, nil, nil, nil, stubVaultService{}, nil, nil, nil, nil, nil).(*noteService)
	mode, noteDTO, err := svc.UpdateCheck(context.Background(), 1, &dto.NoteUpdateCheckRequest{
		Vault:       "vault",
		Path:        "emoji.md",
		PathHash:    "ph",
		ContentHash: canonical,
		Ctime:       900,
		Mtime:       1000,
	})
	require.NoError(t, err)
	assert.Equal(t, "", mode)
	require.NotNil(t, noteDTO)
	assert.Equal(t, canonical, noteDTO.ContentHash)
	repo.AssertExpectations(t)
}

func TestNoteUpdateCheck_UnrelatedMismatchDoesNotRealign(t *testing.T) {
	body := "测试标题 🚀\n"
	note := &domain.Note{
		ID:          102,
		VaultID:     1,
		Path:        "emoji.md",
		PathHash:    "ph",
		Action:      domain.NoteActionCreate,
		Content:     body,
		ContentHash: "unrelated-old-hash",
		Mtime:       1000,
	}

	repo := new(domainmocks.MockNoteRepository)
	repo.On("GetAllByPathHashAndPath", mock.Anything, "ph", "emoji.md", int64(1), int64(1)).
		Return(note, nil)

	svc := NewNoteService(nil, repo, nil, nil, nil, nil, nil, stubVaultService{}, nil, nil, nil, nil, nil).(*noteService)
	mode, _, err := svc.UpdateCheck(context.Background(), 1, &dto.NoteUpdateCheckRequest{
		Vault:       "vault",
		Path:        "emoji.md",
		PathHash:    "ph",
		ContentHash: util.EncodeHash32(body),
		Mtime:       1000,
	})
	require.NoError(t, err)
	assert.Equal(t, "UpdateContent", mode)
	repo.AssertNotCalled(t, "UpdateContentHashIfCurrent", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

func TestNoteModifyOrCreate_IdempotentAfterLegacyHashRealign(t *testing.T) {
	body := "笔记 🚀\n"
	canonical := util.EncodeHash32(body)
	legacy := util.EncodeHash32Codepoint(body)
	require.NotEqual(t, canonical, legacy)

	note := &domain.Note{
		ID:               103,
		VaultID:          1,
		Path:             "emoji.md",
		PathHash:         "ph",
		Action:           domain.NoteActionCreate,
		Content:          body,
		ContentHash:      legacy,
		Mtime:            1000,
		UpdatedTimestamp: 1500,
		Version:          2,
	}

	repo := new(domainmocks.MockNoteRepository)
	repo.On("GetAllByPathHashAndPath", mock.Anything, "ph", "emoji.md", int64(1), int64(1)).
		Return(note, nil)
	repo.On("UpdateContentHashIfCurrent", mock.Anything, int64(103), int64(1), legacy, canonical).
		Return(true, nil)

	svc := NewNoteService(nil, repo, nil, nil, nil, nil, nil, stubVaultService{}, nil, nil, nil, nil, nil)
	isNew, got, err := svc.ModifyOrCreate(context.Background(), 1, &dto.NoteModifyOrCreateRequest{
		Vault:       "vault",
		Path:        "emoji.md",
		PathHash:    "ph",
		Content:     body,
		ContentHash: canonical,
		Mtime:       1000,
	}, true)
	require.NoError(t, err)
	assert.False(t, isNew)
	require.NotNil(t, got)
	assert.Equal(t, canonical, got.ContentHash)
	assert.Equal(t, int64(2), got.Version)
	repo.AssertExpectations(t)
	repo.AssertNotCalled(t, "Update", mock.Anything, mock.Anything, mock.Anything)
}

func TestCanonicalizeLegacyNoteHash(t *testing.T) {
	emojiBody := "内容 🎉"
	canonical := util.EncodeHash32(emojiBody)
	legacy := util.EncodeHash32Codepoint(emojiBody)
	require.NotEqual(t, canonical, legacy)

	assert.Equal(t, canonical, canonicalizeLegacyNoteHash(emojiBody, legacy))
	assert.Equal(t, canonical, canonicalizeLegacyNoteHash(emojiBody, canonical))
	assert.Equal(t, "synthetic-hash", canonicalizeLegacyNoteHash(emojiBody, "synthetic-hash"))
	assert.Equal(t, "ch1", canonicalizeLegacyNoteHash("plain text", "ch1"))
}
