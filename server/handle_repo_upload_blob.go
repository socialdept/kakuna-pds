package server

import (
	"bytes"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/Azure/go-autorest/autorest/to"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/credentials"
	"github.com/aws/aws-sdk-go/aws/session"
	"github.com/aws/aws-sdk-go/service/s3"
	"github.com/haileyok/cocoon/internal/helpers"
	"github.com/haileyok/cocoon/models"
	"github.com/ipfs/go-cid"
	"github.com/labstack/echo/v4"
	"github.com/multiformats/go-multihash"
)

const (
	blockSize = 0x10000
)

// blobMimeType is the type a blob is stored and served with. As in the
// reference PDS, a type detected from the bytes is used over the declared one.
// Text is not detected, so a text blob keeps the declared type.
func blobMimeType(data []byte, declared string) string {
	detected, _, err := mime.ParseMediaType(http.DetectContentType(data))
	if err != nil || detected == "application/octet-stream" || strings.HasPrefix(detected, "text/") {
		return declared
	}
	return detected
}

type ComAtprotoRepoUploadBlobResponse struct {
	Blob struct {
		Type string `json:"$type"`
		Ref  struct {
			Link string `json:"$link"`
		} `json:"ref"`
		MimeType string `json:"mimeType"`
		Size     int    `json:"size"`
	} `json:"blob"`
}

// blobTooLarge is the reference PDS's answer to a blob over the upload limit.
func blobTooLarge(e echo.Context) error {
	return e.JSON(413, map[string]string{"error": "PayloadTooLarge", "message": "request entity too large"})
}

func (s *Server) handleRepoUploadBlob(e echo.Context) error {
	ctx := e.Request().Context()
	logger := s.logger.With("name", "handleRepoUploadBlob")

	urepo := e.Get("repo").(*models.RepoActor)
	if urepo.Repo.TakenDown() {
		return helpers.InputError(e, to.StringPtr("AccountTakedown"))
	}

	limit := s.config.BlobUploadLimit
	if limit > 0 && e.Request().ContentLength > limit {
		return blobTooLarge(e)
	}

	mime := e.Request().Header.Get("content-type")
	if mime == "" {
		mime = "application/octet-stream"
	}

	storage := "sqlite"
	s3Upload := s.s3Config != nil && s.s3Config.BlobstoreEnabled
	if s3Upload {
		storage = "s3"
	}
	blob := models.Blob{
		Did:       urepo.Repo.Did,
		RefCount:  0,
		CreatedAt: s.repoman.clock.Next().String(),
		Storage:   storage,
	}

	if err := s.db.Create(ctx, &blob, nil).Error; err != nil {
		logger.Error("error creating new blob in db", "error", err)
		return helpers.ServerError(e, nil)
	}

	read := 0
	part := 0

	buf := make([]byte, 0x10000)
	fulldata := new(bytes.Buffer)

	body := io.Reader(e.Request().Body)
	if limit > 0 {
		body = io.LimitReader(body, limit+1)
	}

	for {
		n, err := io.ReadFull(body, buf)
		if err == io.ErrUnexpectedEOF || err == io.EOF {
			if n == 0 {
				break
			}
		} else if err != nil && err != io.ErrUnexpectedEOF {
			logger.Error("error reading blob", "error", err)
			return helpers.ServerError(e, nil)
		}

		data := buf[:n]
		read += n
		if limit > 0 && int64(read) > limit {
			s.db.Exec(ctx, "DELETE FROM blob_parts WHERE blob_id = ?", nil, blob.ID)
			s.db.Exec(ctx, "DELETE FROM blobs WHERE id = ?", nil, blob.ID)
			return blobTooLarge(e)
		}
		fulldata.Write(data)

		if !s3Upload {
			blobPart := models.BlobPart{
				BlobID: blob.ID,
				Idx:    part,
				Data:   data,
			}

			if err := s.db.Create(ctx, &blobPart, nil).Error; err != nil {
				logger.Error("error adding blob part to db", "error", err)
				return helpers.ServerError(e, nil)
			}
		}
		part++

		if n < blockSize {
			break
		}
	}

	mime = blobMimeType(fulldata.Bytes(), mime)

	c, err := cid.NewPrefixV1(cid.Raw, multihash.SHA2_256).Sum(fulldata.Bytes())
	if err != nil {
		logger.Error("error creating cid prefix", "error", err)
		return helpers.ServerError(e, nil)
	}
	if s.kakunaBlobTakenDown(ctx, urepo.Repo.Did, c) { // kakuna: a taken-down blob cannot be uploaded again
		return s.kakunaRefuseBlobUpload(e, blob.ID)
	}

	if s3Upload {
		config := &aws.Config{
			Region:      aws.String(s.s3Config.Region),
			Credentials: credentials.NewStaticCredentials(s.s3Config.AccessKey, s.s3Config.SecretKey, ""),
		}

		if s.s3Config.Endpoint != "" {
			config.Endpoint = aws.String(s.s3Config.Endpoint)
			config.S3ForcePathStyle = aws.Bool(true)
		}

		sess, err := session.NewSession(config)
		if err != nil {
			logger.Error("error creating aws session", "error", err)
			return helpers.ServerError(e, nil)
		}

		svc := s3.New(sess)

		if _, err := svc.PutObject(&s3.PutObjectInput{
			Bucket: aws.String(s.s3Config.Bucket),
			Key:    aws.String(fmt.Sprintf("blobs/%s/%s", urepo.Repo.Did, c.String())),
			Body:   bytes.NewReader(fulldata.Bytes()),
		}); err != nil {
			logger.Error("error uploading blob to s3", "error", err)
			return helpers.ServerError(e, nil)
		}
	}

	unlock := s.lockRepoWrite(urepo.Repo.Did)
	defer unlock()
	var records []models.Record
	if err := s.db.Client().WithContext(ctx).Select("value").Where("did = ?", urepo.Repo.Did).Find(&records).Error; err != nil {
		logger.Error("error reading blob references", "error", err)
		return helpers.ServerError(e, nil)
	}
	refs, err := countBlobRefs(records)
	if err != nil {
		logger.Error("error decoding blob references", "error", err)
		return helpers.ServerError(e, nil)
	}
	if err := s.db.Exec(ctx, "UPDATE blobs SET cid = ?, ref_count = ?, mime_type = ?, size = ? WHERE id = ?", nil, c.Bytes(), refs[c], mime, read, blob.ID).Error; err != nil {
		logger.Error("error updating blob", "error", err)
		return helpers.ServerError(e, nil)
	}

	resp := ComAtprotoRepoUploadBlobResponse{}
	resp.Blob.Type = "blob"
	resp.Blob.Ref.Link = c.String()
	resp.Blob.MimeType = mime
	resp.Blob.Size = read

	return e.JSON(200, resp)
}
