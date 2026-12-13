package handlers

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/whale-net/everything/libs/go/s3"
	"github.com/whale-net/everything/manmanv2/models"
	"github.com/whale-net/everything/manmanv2/api/repository"
	pb "github.com/whale-net/everything/manmanv2/protos"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// backupDownloadURLTTL bounds how long a backup archive's presigned download
// URL stays valid -- short-lived (matching Workshop's cacheURLTTL precedent,
// manmanv2/api/handlers/workshop/cache.go), but long enough for a Server
// Manager to click "Download" on the run detail page and have the browser
// actually start fetching a potentially large archive before it expires.
const backupDownloadURLTTL = 15 * time.Minute

type BackupHandler struct {
	backupRepo  repository.BackupRepository
	sessionRepo repository.SessionRepository
	s3Client    *s3.Client
}

func NewBackupHandler(backupRepo repository.BackupRepository, sessionRepo repository.SessionRepository, s3Client *s3.Client) *BackupHandler {
	return &BackupHandler{
		backupRepo:  backupRepo,
		sessionRepo: sessionRepo,
		s3Client:    s3Client,
	}
}

func (h *BackupHandler) CreateBackup(ctx context.Context, req *pb.CreateBackupRequest) (*pb.CreateBackupResponse, error) {
	// Verify session exists
	_, err := h.sessionRepo.Get(ctx, req.SessionId)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "session not found: %v", err)
	}

	// TODO: Phase 4 - Trigger backup via RabbitMQ to host manager
	// The host manager will:
	// 1. Create tarball of /data/gsc-{env}-{sgc_id} directory
	// 2. Upload tarball to S3
	// 3. Report back S3 URL and size via RabbitMQ
	//
	// For now, this is a stub that would fail in production
	return nil, status.Error(codes.Unimplemented, "backup creation requires host manager integration (Phase 4)")

	// This code will be uncommented in Phase 4:
	/*
	backup := &manman.Backup{
		SessionID:          req.SessionId,
		ServerGameConfigID: session.SGCID,
		S3URL:              "", // Will be set by host manager
		SizeBytes:          0,  // Will be set by host manager
		Description:        &req.Description,
		CreatedAt:          time.Now(),
	}

	backup, err = h.backupRepo.Create(ctx, backup)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to create backup: %v", err)
	}

	return &pb.CreateBackupResponse{
		Backup: backupToProto(backup),
	}, nil
	*/
}

func (h *BackupHandler) ListBackups(ctx context.Context, req *pb.ListBackupsRequest) (*pb.ListBackupsResponse, error) {
	pageSize := int(req.PageSize)
	if pageSize <= 0 {
		pageSize = 50
	}
	if pageSize > 100 {
		pageSize = 100
	}

	offset := 0
	if req.PageToken != "" {
		var err error
		offset, err = decodePageToken(req.PageToken)
		if err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "invalid page token: %v", err)
		}
	}

	filter := repository.BackupListFilter{}
	if req.ServerGameConfigId > 0 {
		filter.SGCID = &req.ServerGameConfigId
	}
	if req.SessionId > 0 {
		filter.SessionID = &req.SessionId
	}
	if req.VolumeId > 0 {
		filter.VolumeID = &req.VolumeId
	}
	if req.BackupConfigId > 0 {
		filter.BackupConfigID = &req.BackupConfigId
	}
	if req.Status != "" {
		switch req.Status {
		case manman.BackupStatusPending, manman.BackupStatusRunning, manman.BackupStatusCompleted, manman.BackupStatusFailed:
			filter.Status = &req.Status
		default:
			return nil, status.Errorf(codes.InvalidArgument, "unknown status %q", req.Status)
		}
	}

	rows, err := h.backupRepo.List(ctx, filter, pageSize+1, offset)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to list backups: %v", err)
	}

	var nextPageToken string
	if len(rows) > pageSize {
		rows = rows[:pageSize]
		nextPageToken = encodePageToken(offset + pageSize)
	}

	pbBackups := make([]*pb.Backup, len(rows))
	items := make([]*pb.BackupListItem, len(rows))
	for i, row := range rows {
		pbBackups[i] = backupToProto(row.Backup)
		items[i] = &pb.BackupListItem{
			Backup:               pbBackups[i],
			ServerGameConfigName: row.ServerGameConfigName,
			GameConfigName:       row.GameConfigName,
			VolumeName:           row.VolumeName,
			ServerName:           row.ServerName,
		}
	}

	return &pb.ListBackupsResponse{
		Backups:       pbBackups,
		Items:         items,
		NextPageToken: nextPageToken,
	}, nil
}

func (h *BackupHandler) GetBackup(ctx context.Context, req *pb.GetBackupRequest) (*pb.GetBackupResponse, error) {
	backup, err := h.backupRepo.Get(ctx, req.BackupId)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "backup not found: %v", err)
	}

	return &pb.GetBackupResponse{
		Backup: backupToProto(backup),
	}, nil
}

func (h *BackupHandler) DeleteBackup(ctx context.Context, req *pb.DeleteBackupRequest) (*pb.DeleteBackupResponse, error) {
	// Get backup to find S3 URL
	backup, err := h.backupRepo.Get(ctx, req.BackupId)
	if err != nil {
		slog.Warn("delete requested for unknown backup", "backup_id", req.BackupId, "error", err)
		return nil, status.Errorf(codes.NotFound, "backup not found: %v", err)
	}

		if backup.S3URL == nil {
		slog.Warn("backup delete rejected: no S3 URL", "backup_id", req.BackupId)
		return nil, status.Error(codes.FailedPrecondition, "backup has no S3 URL")
	}
	s3Key, err := extractS3Key(*backup.S3URL, h.bucket())
	if err != nil {
		slog.Warn("backup delete rejected: invalid S3 URL", "backup_id", req.BackupId, "s3_url", *backup.S3URL, "error", err)
		return nil, status.Errorf(codes.Internal, "invalid S3 URL: %v", err)
	}

	// Delete from S3
	if err := h.s3Client.Delete(ctx, s3Key); err != nil {
		slog.Warn("failed to delete backup from S3", "backup_id", req.BackupId, "s3_key", s3Key, "error", err)
		return nil, status.Errorf(codes.Internal, "failed to delete from S3: %v", err)
	}

	// Delete from database
	if err := h.backupRepo.Delete(ctx, req.BackupId); err != nil {
		slog.Warn("failed to delete backup record", "backup_id", req.BackupId, "error", err)
		return nil, status.Errorf(codes.Internal, "failed to delete backup: %v", err)
	}

	slog.Info("backup deleted", "backup_id", req.BackupId, "session_id", backup.SessionID)

	return &pb.DeleteBackupResponse{}, nil
}

// GetBackupDownloadURL issues a short-lived pre-signed public S3 GET URL for
// one backup run's archive, mirroring Workshop's GetCacheDownloadURL pattern
// (manmanv2/api/handlers/workshop/cache.go): signed against the public
// endpoint so a browser can fetch it directly, scoped to exactly this one
// object key. A run with no S3 object yet (pending/running/failed) is a
// FailedPrecondition, not a NotFound -- the run itself exists, it just has
// nothing to download yet.
func (h *BackupHandler) GetBackupDownloadURL(ctx context.Context, req *pb.GetBackupDownloadURLRequest) (*pb.GetBackupDownloadURLResponse, error) {
	backup, err := h.backupRepo.Get(ctx, req.BackupId)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "backup not found: %v", err)
	}

	if backup.S3URL == nil {
		return nil, status.Error(codes.FailedPrecondition, "backup has no S3 URL")
	}
	s3Key, err := extractS3Key(*backup.S3URL, h.bucket())
	if err != nil {
		slog.Warn("backup download rejected: invalid S3 URL", "backup_id", req.BackupId, "s3_url", *backup.S3URL, "error", err)
		return nil, status.Errorf(codes.Internal, "invalid S3 URL: %v", err)
	}

	presignedURL, err := h.s3Client.PresignPublicGetURL(ctx, s3Key, backupDownloadURLTTL)
	if err != nil {
		slog.Warn("failed to presign backup download URL", "backup_id", req.BackupId, "error", err)
		return nil, status.Errorf(codes.Internal, "failed to generate presigned URL: %v", err)
	}
	expiresAt := time.Now().Add(backupDownloadURLTTL)

	// Log the run identity and expiry, never the URL or its query string.
	slog.Info("issued backup download URL", "backup_id", req.BackupId, "expires_at", expiresAt.Unix())

	resp := &pb.GetBackupDownloadURLResponse{
		PresignedUrl: presignedURL,
		ExpiresAt:    expiresAt.Unix(),
	}
	if backup.SizeBytes != nil {
		resp.SizeBytes = *backup.SizeBytes
	}
	return resp, nil
}

func backupToProto(b *manman.Backup) *pb.Backup {
	pbBackup := &pb.Backup{
		BackupId:           b.BackupID,
		SessionId:          b.SessionID,
		ServerGameConfigId: b.ServerGameConfigID,
		Status:             b.Status,
		TriggerSource:      b.TriggerSource,
		CreatedAt:          b.CreatedAt.Unix(),
	}

	if b.S3URL != nil {
		pbBackup.S3Url = *b.S3URL
	}
	if b.SizeBytes != nil {
		pbBackup.SizeBytes = *b.SizeBytes
	}
	if b.Description != nil {
		pbBackup.Description = *b.Description
	}
	if b.ErrorMessage != nil {
		pbBackup.ErrorMessage = *b.ErrorMessage
	}
	if b.BackupConfigID != nil {
		pbBackup.BackupConfigId = *b.BackupConfigID
	}
	if b.VolumeID != nil {
		pbBackup.VolumeId = *b.VolumeID
	}

	return pbBackup
}

// extractS3Key returns the object key for a stored backup S3 URL.
//
// Two formats exist in the backups table and both must keep working:
//   - "s3://<key>" -- what the host writes today (manmanv2/host/backup.go):
//     it only knows the key, not the bucket, e.g. "s3://backups/5/1/21871.tar.gz".
//   - "s3://<bucket>/<key>" -- bucket-qualified form.
//
// The leading segment is stripped only when it equals the configured bucket;
// otherwise the whole remainder is the key. Treating the first segment as a
// bucket unconditionally dropped the "backups/" prefix and produced
// NoSuchKey on download / a no-op delete (argok8s#334 follow-up).
func extractS3Key(s3URL, bucket string) (string, error) {
	const prefix = "s3://"
	if !strings.HasPrefix(s3URL, prefix) {
		return "", fmt.Errorf("invalid S3 URL: must start with s3://")
	}
	key := strings.TrimPrefix(s3URL, prefix)
	if bucket != "" {
		key = strings.TrimPrefix(key, bucket+"/")
	}
	if key == "" || key == bucket {
		return "", fmt.Errorf("invalid S3 URL: no key found")
	}
	return key, nil
}

// bucket returns the configured S3 bucket, or "" when no client is wired
// (unit tests construct the handler with a nil s3Client).
func (h *BackupHandler) bucket() string {
	if h.s3Client == nil {
		return ""
	}
	return h.s3Client.GetBucket()
}
