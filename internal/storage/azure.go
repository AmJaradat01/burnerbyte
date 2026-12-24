package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/bloberror"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blockblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/container"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/sas"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/service"
)

// Azure Blob Storage goes through the official SDK (azblob, azidentity for
// managed and workload identity). azblob is held at v1.8.0: from v1.8.1 its
// container package links Apache Arrow (for a query feature not used here),
// which adds about 6 MB to each binary. Check that before raising it.

// azureProvider is one Azure Blob Storage container.
type azureProvider struct {
	container  *container.Client
	service    *service.Client // token credential only: user delegation SAS
	sharedKey  *container.SharedKeyCredential
	serviceURL string
	name       string
	create     bool
}

// azureConnString is the part of an Azure connection string the provider
// uses: the blob service URL and either an account key or a SAS.
type azureConnString struct {
	ServiceURL  string
	AccountName string
	AccountKey  string
	SAS         string
}

// parseAzureConnectionString reads the keys Azure's own parser reads
// (DefaultEndpointsProtocol, AccountName, AccountKey, EndpointSuffix,
// BlobEndpoint, SharedAccessSignature).
func parseAzureConnectionString(s string) (azureConnString, error) {
	kv := map[string]string{}
	for _, part := range strings.Split(strings.TrimRight(strings.TrimSpace(s), ";"), ";") {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			return azureConnString{}, invalid("connection_string is not an Azure storage connection string")
		}
		kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	proto := kv["DefaultEndpointsProtocol"]
	if proto == "" {
		proto = "https"
	}
	suffix := kv["EndpointSuffix"]
	if suffix == "" {
		suffix = "core.windows.net"
	}
	out := azureConnString{AccountName: kv["AccountName"], AccountKey: kv["AccountKey"], SAS: strings.TrimPrefix(kv["SharedAccessSignature"], "?")}
	switch {
	case kv["BlobEndpoint"] != "":
		out.ServiceURL = kv["BlobEndpoint"]
	case out.AccountName != "":
		out.ServiceURL = proto + "://" + out.AccountName + ".blob." + suffix
	default:
		return azureConnString{}, invalid("connection_string needs AccountName or BlobEndpoint")
	}
	if u, err := url.Parse(out.ServiceURL); err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return azureConnString{}, invalid("connection_string has an invalid blob endpoint")
	}
	out.ServiceURL = strings.TrimRight(out.ServiceURL, "/")
	if (out.AccountName == "" || out.AccountKey == "") && out.SAS == "" {
		return azureConnString{}, invalid("connection_string needs AccountKey or SharedAccessSignature")
	}
	return out, nil
}

// azureServiceURL is the blob service URL, without a trailing slash.
func azureServiceURL(cfg ProviderConfig, sec ProviderSecret) string {
	if cfg.AuthMode == AuthConnectionString {
		cs, err := parseAzureConnectionString(sec.ConnectionString)
		if err != nil {
			return ""
		}
		return cs.ServiceURL
	}
	if cfg.Endpoint != "" {
		return strings.TrimRight(cfg.Endpoint, "/")
	}
	return "https://" + cfg.AccountName + ".blob.core.windows.net"
}

func newAzureProvider(cfg ProviderConfig, sec ProviderSecret, opts BuildOptions) (*azureProvider, error) {
	clientOpts := &container.ClientOptions{ClientOptions: azcore.ClientOptions{
		Transport: &http.Client{Transport: httpTransport(opts), Timeout: opts.Timeout},
		Retry:     policy.RetryOptions{MaxRetries: 2},
	}}
	svcURL := azureServiceURL(cfg, sec)
	if svcURL == "" {
		return nil, invalid("the Azure blob service URL could not be determined")
	}
	p := &azureProvider{serviceURL: svcURL, name: cfg.Bucket, create: cfg.CreateBucket}
	containerURL := svcURL + "/" + url.PathEscape(cfg.Bucket)
	var err error
	switch cfg.AuthMode {
	case AuthSharedKey:
		p.sharedKey, err = container.NewSharedKeyCredential(cfg.AccountName, sec.AccountKey)
		if err != nil {
			return nil, invalid("account_key is not a valid storage account key")
		}
		p.container, err = container.NewClientWithSharedKeyCredential(containerURL, p.sharedKey, clientOpts)
	case AuthSAS:
		p.container, err = container.NewClientWithNoCredential(containerURL+"?"+sec.SASToken, clientOpts)
	case AuthConnectionString:
		cs, perr := parseAzureConnectionString(sec.ConnectionString)
		if perr != nil {
			return nil, perr
		}
		containerURL = cs.ServiceURL + "/" + url.PathEscape(cfg.Bucket)
		if cs.AccountName != "" && cs.AccountKey != "" {
			p.sharedKey, err = container.NewSharedKeyCredential(cs.AccountName, cs.AccountKey)
			if err != nil {
				return nil, invalid("the connection string's AccountKey is not valid")
			}
			p.container, err = container.NewClientWithSharedKeyCredential(containerURL, p.sharedKey, clientOpts)
		} else {
			p.container, err = container.NewClientWithNoCredential(containerURL+"?"+cs.SAS, clientOpts)
		}
	case AuthDefaultCredential:
		// Managed identity, workload identity, environment or Azure CLI.
		// Token requests keep their own transport (the instance metadata
		// endpoint is link-local and not owner input).
		cred, cerr := azidentity.NewDefaultAzureCredential(nil)
		if cerr != nil {
			return nil, fmt.Errorf("azure default credential: %w", cerr)
		}
		p.container, err = container.NewClient(containerURL, cred, clientOpts)
		if err == nil {
			p.service, err = service.NewClient(svcURL, cred, &service.ClientOptions{ClientOptions: clientOpts.ClientOptions})
		}
	default:
		return nil, invalid("unknown auth_mode %q", cfg.AuthMode)
	}
	if err != nil {
		return nil, fmt.Errorf("create azure client: %w", err)
	}
	return p, nil
}

func (p *azureProvider) Kind() string { return KindAzure }

func azureErr(err error) error {
	if err == nil {
		return nil
	}
	if bloberror.HasCode(err, bloberror.BlobNotFound) {
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	var re *azcore.ResponseError
	if errors.As(err, &re) && re.StatusCode == http.StatusNotFound && !bloberror.HasCode(err, bloberror.ContainerNotFound) {
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	return err
}

func (p *azureProvider) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error {
	bb := p.container.NewBlockBlobClient(key)
	headers := &blob.HTTPHeaders{}
	if contentType != "" {
		headers.BlobContentType = &contentType
	}
	if size >= 0 && size <= 4<<20 {
		// Small objects: one Put Blob request, no block list.
		data, err := io.ReadAll(io.LimitReader(r, size+1))
		if err != nil {
			return err
		}
		if int64(len(data)) != size {
			return fmt.Errorf("short read: %d of %d bytes", len(data), size)
		}
		_, err = bb.UploadBuffer(ctx, data, &blockblob.UploadBufferOptions{HTTPHeaders: headers})
		return err
	}
	_, err := bb.UploadStream(ctx, r, &blockblob.UploadStreamOptions{HTTPHeaders: headers})
	return err
}

func (p *azureProvider) Get(ctx context.Context, key string) (io.ReadCloser, ObjectInfo, error) {
	resp, err := p.container.NewBlobClient(key).DownloadStream(ctx, nil)
	if err != nil {
		return nil, ObjectInfo{}, azureErr(err)
	}
	info := ObjectInfo{Key: key}
	if resp.ContentLength != nil {
		info.Size = *resp.ContentLength
	}
	if resp.LastModified != nil {
		info.LastModified = *resp.LastModified
	}
	if resp.ContentType != nil {
		info.ContentType = *resp.ContentType
	}
	return resp.Body, info, nil
}

func (p *azureProvider) Stat(ctx context.Context, key string) (ObjectInfo, error) {
	props, err := p.container.NewBlobClient(key).GetProperties(ctx, nil)
	if err != nil {
		return ObjectInfo{}, azureErr(err)
	}
	info := ObjectInfo{Key: key}
	if props.ContentLength != nil {
		info.Size = *props.ContentLength
	}
	if props.LastModified != nil {
		info.LastModified = *props.LastModified
	}
	if props.ContentType != nil {
		info.ContentType = *props.ContentType
	}
	return info, nil
}

func (p *azureProvider) Delete(ctx context.Context, key string) error {
	include := blob.DeleteSnapshotsOptionTypeInclude
	_, err := p.container.NewBlobClient(key).Delete(ctx, &blob.DeleteOptions{DeleteSnapshots: &include})
	if err != nil && !IsNotFound(azureErr(err)) {
		return err
	}
	return nil
}

// DeleteMany deletes with a few requests in flight. (Blob batch requests
// need an account-level SAS or key, which a container-scoped login does not
// have, so they are not used.)
func (p *azureProvider) DeleteMany(ctx context.Context, keys []string) []KeyError {
	return deleteParallel(ctx, p, keys, 8)
}

func (p *azureProvider) List(ctx context.Context, prefix, token string, limit int) ([]ObjectInfo, string, error) {
	if limit <= 0 {
		return nil, "", nil
	}
	if limit > 5000 {
		limit = 5000
	}
	n := int32(limit)
	opts := &container.ListBlobsFlatOptions{MaxResults: &n}
	if prefix != "" {
		opts.Prefix = &prefix
	}
	if token != "" {
		opts.Marker = &token
	}
	pager := p.container.NewListBlobsFlatPager(opts)
	if !pager.More() {
		return nil, "", nil
	}
	resp, err := pager.NextPage(ctx)
	if err != nil {
		return nil, "", err
	}
	var out []ObjectInfo
	if resp.Segment != nil {
		for _, it := range resp.Segment.BlobItems {
			if it == nil || it.Name == nil {
				continue
			}
			o := ObjectInfo{Key: *it.Name}
			if it.Properties != nil {
				if it.Properties.ContentLength != nil {
					o.Size = *it.Properties.ContentLength
				}
				if it.Properties.LastModified != nil {
					o.LastModified = *it.Properties.LastModified
				}
				if it.Properties.ContentType != nil {
					o.ContentType = *it.Properties.ContentType
				}
			}
			out = append(out, o)
		}
	}
	next := ""
	if resp.NextMarker != nil {
		next = *resp.NextMarker
	}
	return out, next, nil
}

// SignedURL issues a read-only blob SAS: signed with the account key, or a
// user delegation SAS when signed in with an Entra ID identity. A login with
// a SAS token cannot sign new links.
func (p *azureProvider) SignedURL(ctx context.Context, key string, expiry time.Duration, filename string) (string, error) {
	now := time.Now().UTC()
	proto := sas.ProtocolHTTPS
	if strings.HasPrefix(p.serviceURL, "http://") {
		proto = sas.ProtocolHTTPSandHTTP // local emulator
	}
	values := sas.BlobSignatureValues{
		Protocol:           proto,
		StartTime:          now.Add(-5 * time.Minute),
		ExpiryTime:         now.Add(expiry),
		Permissions:        (&sas.BlobPermissions{Read: true}).String(),
		ContainerName:      p.name,
		BlobName:           key,
		ContentDisposition: ContentDisposition(filename),
		ContentType:        "application/octet-stream",
	}
	var qp sas.QueryParameters
	var err error
	switch {
	case p.sharedKey != nil:
		qp, err = values.SignWithSharedKey(p.sharedKey)
	case p.service != nil:
		start, end := values.StartTime.Format(sas.TimeFormat), values.ExpiryTime.Format(sas.TimeFormat)
		udc, uerr := p.service.GetUserDelegationCredential(ctx, service.KeyInfo{Start: &start, Expiry: &end}, nil)
		if uerr != nil {
			return "", fmt.Errorf("user delegation key: %w", uerr)
		}
		qp, err = values.SignWithUserDelegation(udc)
	default:
		return "", ErrSignedURLUnsupported
	}
	if err != nil {
		return "", err
	}
	return p.container.NewBlobClient(key).URL() + "?" + qp.Encode(), nil
}

// ValidateBucket lists one blob: it proves the container exists and the
// login may list it, which the orphan sweep needs, without the container
// read permission a least-privilege SAS lacks.
func (p *azureProvider) ValidateBucket(ctx context.Context) error {
	one := int32(1)
	_, err := p.container.NewListBlobsFlatPager(&container.ListBlobsFlatOptions{MaxResults: &one}).NextPage(ctx)
	if err == nil {
		return nil
	}
	if !bloberror.HasCode(err, bloberror.ContainerNotFound) {
		return fmt.Errorf("check container %q: %w", p.name, err)
	}
	if !p.create {
		return fmt.Errorf("container %q does not exist", p.name)
	}
	if _, err := p.container.Create(ctx, nil); err != nil && !bloberror.HasCode(err, bloberror.ContainerAlreadyExists) {
		return fmt.Errorf("create container %q: %w", p.name, err)
	}
	return nil
}

// deleteParallel deletes keys with up to n requests in flight.
func deleteParallel(ctx context.Context, p Provider, keys []string, n int) []KeyError {
	var (
		mu  sync.Mutex
		out []KeyError
		wg  sync.WaitGroup
	)
	sem := make(chan struct{}, n)
	for _, k := range keys {
		wg.Add(1)
		sem <- struct{}{}
		go func(k string) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := p.Delete(ctx, k); err != nil {
				mu.Lock()
				out = append(out, KeyError{Key: k, Err: err})
				mu.Unlock()
			}
		}(k)
	}
	wg.Wait()
	return out
}
