package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cespare/xxhash/v2"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

var errOpenAIWSSessionPreempted = errors.New("openai ws session preempted by newer request")

const (
	openAIWSSessionPreemptOwnerTTL      = 2 * time.Hour
	openAIWSSessionPreemptWatchInterval = 2 * time.Second
	openAIWSSessionPreemptCachePrefix   = "wspreempt:"
	// openAIWSSessionPreemptCloseGrace 是被抢占连接从收到关闭帧到被取消的最长等待：
	// 关闭帧在 Close 一开始就写出，其余时间只是等对端回应，到点直接取消。
	openAIWSSessionPreemptCloseGrace    = time.Second
	openAIWSSessionPreemptedCloseReason = "session preempted by a newer connection"
)

// openAIWSPreemptClientCloser 是被抢占时用来给旧客户端发关闭帧的连接，*coderws.Conn 满足该接口。
type openAIWSPreemptClientCloser interface {
	Close(code coderws.StatusCode, reason string) error
}

// openAIWSSessionPreemptState 随抢占上下文传递：preempted 在关闭帧发出前就置位，
// 让旧连接在被取消之前遇到的读写错误也能归类为“被抢占”。
type openAIWSSessionPreemptState struct {
	scope     string
	preempted atomic.Bool
	mu        sync.Mutex
	retired   bool
	waiting   bool // between completed turns, protected by mu
}

// The read/retire race has one winner. A frame read after ownership changed
// must never start a new turn on the old lease, even during the close grace.
func (state *openAIWSSessionPreemptState) setWaiting(waiting bool) bool {
	if state == nil {
		return true
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.retired {
		return false
	}
	state.waiting = waiting
	return true
}

// Serialize local bindings with retirement. A late handshake/completion or a
// Redis watch that was already in flight must not touch the successor's state.
func (state *openAIWSSessionPreemptState) whileActive(update func()) {
	if state == nil {
		update()
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if !state.retired {
		update()
	}
}

func openAIWSIngressOwner(ctx context.Context) *openAIWSSessionPreemptState {
	state, _ := ctx.Value(openAIWSSessionPreemptContextKey{}).(*openAIWSSessionPreemptState)
	return state
}

// OpenAIWSSessionPreemptionCache is an optional GatewayCache capability. The
// production Redis cache implements all operations atomically; cache stubs do
// not need to implement it for ordinary gateway tests.
type OpenAIWSSessionPreemptionCache interface {
	ClaimOpenAIResponsesSessionWindow(ctx context.Context, groupID int64, sessionHash string, owner []byte, ttl time.Duration) ([]byte, error)
	CompareAndRefreshOpenAIResponsesSessionWindow(ctx context.Context, groupID int64, sessionHash string, expected []byte, ttl time.Duration) (bool, error)
	CompareAndDeleteOpenAIResponsesSessionWindow(ctx context.Context, groupID int64, sessionHash string, expected []byte) (bool, error)
}

func NewOpenAIWSSessionPreemptedError() error {
	return errOpenAIWSSessionPreempted
}

type openAIWSSessionPreemptKey struct {
	groupID     int64
	apiKeyID    int64
	sessionHash string
}

type openAIWSSessionPreemptContextKey struct{}

// BeginOpenAIWSIngressSessionPreemption keeps a persistent inbound WS session
// registered across upstream retry attempts. Nested forwarding calls reuse the
// registration so returning from one attempt cannot create a preemption gap.
func (s *OpenAIGatewayService) BeginOpenAIWSIngressSessionPreemption(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	firstClientMessage []byte,
) (context.Context, func(), bool) {
	return s.BeginOpenAIWSIngressSessionPreemptionWithClient(ctx, c, account, firstClientMessage, nil)
}

// BeginOpenAIWSIngressSessionPreemptionWithClient 与 BeginOpenAIWSIngressSessionPreemption 相同，
// 另外登记客户端连接：本连接被更新的连接取代时，先给它发带原因的关闭帧，再取消上下文，
// 客户端因此能立即重试，而不是在裸断开后静默等到空闲超时。
func (s *OpenAIGatewayService) BeginOpenAIWSIngressSessionPreemptionWithClient(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	firstClientMessage []byte,
	clientConn openAIWSPreemptClientCloser,
) (context.Context, func(), bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	if state := openAIWSIngressOwner(ctx); state != nil {
		return ctx, func() {}, true
	}
	if s != nil && s.cfg != nil && s.cfg.Gateway.OpenAIWS.ModeRouterV2Enabled && account != nil {
		switch account.ResolveOpenAIResponsesWebSocketV2Mode(s.cfg.Gateway.OpenAIWS.IngressModeDefault) {
		case OpenAIWSIngressModePassthrough, OpenAIWSIngressModeHTTPBridge:
			// These modes own their upstream transport and replay state per
			// inbound connection. Sharing a sticky/cache identity does not mean
			// a new connection should cancel an independent in-flight request.
			return ctx, func() {}, false
		}
	}

	preemptScope := ""
	preemptGroupID := getOpenAIGroupIDFromContext(c)
	preemptAPIKeyID := getAPIKeyIDFromContext(c)
	if account != nil && account.Platform == PlatformOpenAI && account.Type == AccountTypeOAuth {
		var threadID string
		preemptScope, threadID = resolveOpenAIWSExecutionScope(c, firstClientMessage, preemptAPIKeyID)
		if threadID != "" && preemptScope == "" {
			// Keep this socket connection-local even if a failover frame omits
			// the original memory metadata. No registry entry or Redis lease.
			local := &openAIWSSessionPreemptState{}
			return context.WithValue(ctx, openAIWSSessionPreemptContextKey{}, local), func() {}, true
		}
	}
	// Only the retiring owner knows whether a turn was actually interrupted.
	// Capture small values, not the Gin context or the first (possibly huge) frame.
	var notifyPreempted func(bool)
	if clientConn != nil && preemptScope != "" {
		lane := resolveOpenAIWSExecutionLane(c, firstClientMessage)
		if lane == "" {
			lane = "main"
		}
		accountID := account.ID
		notifyPreempted = func(idle bool) {
			if idle {
				logOpenAIWSModeInfo("ingress_ws_idle_replaced account_id=%d close_code=1000", accountID)
				_ = clientConn.Close(coderws.StatusNormalClosure, "idle connection replaced")
				return
			}
			logOpenAIWSModeInfo(
				"ingress_ws_session_preempted account_id=%d group_id=%d api_key_id=%d identity=thread scope=%s lane=%s close_code=1013",
				accountID, preemptGroupID, preemptAPIKeyID, truncateOpenAIWSLogValue(preemptScope, 12), truncateOpenAIWSLogValue(lane, openAIWSIDValueMaxLen),
			)
			_ = clientConn.Close(coderws.StatusTryAgainLater, openAIWSSessionPreemptedCloseReason)
		}
	}
	preemptCtx, cleanup, armed, _ := s.beginOpenAIWSSessionPreemptContext(
		ctx, account, preemptGroupID, preemptAPIKeyID, preemptScope, false, notifyPreempted,
	)
	return preemptCtx, cleanup, armed
}

func newOpenAIWSSessionPreemptKey(groupID, apiKeyID int64, sessionHash string) (openAIWSSessionPreemptKey, bool) {
	sessionHash = strings.TrimSpace(sessionHash)
	if groupID <= 0 || apiKeyID <= 0 || sessionHash == "" {
		return openAIWSSessionPreemptKey{}, false
	}
	return openAIWSSessionPreemptKey{groupID: groupID, apiKeyID: apiKeyID, sessionHash: sessionHash}, true
}

func openAIWSSessionPreemptCacheHash(apiKeyID int64, sessionHash string) string {
	return fmt.Sprintf("%s%d:%s", openAIWSSessionPreemptCachePrefix, apiKeyID, strings.TrimSpace(sessionHash))
}

type openAIWSSessionPreemptEntry struct {
	generation uint64
	cancel     func()
}

type openAIWSSessionPreemptRegistry struct {
	// Keep Redis claims and local replacements in the same order for a key
	// without holding the registry mutex across network I/O.
	claims [256]sync.Mutex
	mu     sync.Mutex
	next   uint64
	active map[openAIWSSessionPreemptKey]openAIWSSessionPreemptEntry
}

func (r *openAIWSSessionPreemptRegistry) Begin(key openAIWSSessionPreemptKey, cancel func()) (cleanup func(), preemptedPrevious bool) {
	if r == nil || strings.TrimSpace(key.sessionHash) == "" {
		return func() {}, false
	}
	r.mu.Lock()
	if r.active == nil {
		r.active = make(map[openAIWSSessionPreemptKey]openAIWSSessionPreemptEntry)
	}
	r.next++
	generation := r.next
	previous, hadPrevious := r.active[key]
	r.active[key] = openAIWSSessionPreemptEntry{generation: generation, cancel: cancel}
	r.mu.Unlock()
	if hadPrevious && previous.cancel != nil {
		previous.cancel()
	}
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		current, ok := r.active[key]
		if ok && current.generation == generation {
			delete(r.active, key)
		}
	}, hadPrevious
}

func (s *OpenAIGatewayService) beginOpenAIWSSessionPreemptContext(
	ctx context.Context,
	account *Account,
	groupID, apiKeyID int64,
	sessionHash string,
	httpIngressWSOneShot bool,
	notifyPreempted func(idle bool),
) (context.Context, func(), bool, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	if s == nil || account == nil || account.Platform != PlatformOpenAI || account.Type != AccountTypeOAuth || httpIngressWSOneShot {
		return ctx, func() {}, false, false
	}
	key, ok := newOpenAIWSSessionPreemptKey(groupID, apiKeyID, sessionHash)
	if !ok {
		return ctx, func() {}, false, false
	}

	state := &openAIWSSessionPreemptState{scope: key.sessionHash}
	preemptCtx, cancel := context.WithCancelCause(context.WithValue(ctx, openAIWSSessionPreemptContextKey{}, state))
	ownerToken := uuid.NewString()
	clearBindings := func() {
		store := s.getOpenAIWSStateStore()
		store.DeleteSessionTurnState(key.groupID, key.sessionHash)
		store.DeleteSessionConn(key.groupID, key.sessionHash)
	}
	preempt := func(lostRemoteOwner bool) {
		state.whileActive(func() {
			state.retired = true
			idle := state.waiting
			cause := errOpenAIWSSessionPreempted
			if idle {
				cause = context.Canceled
			} else {
				state.preempted.Store(true)
			}
			if lostRemoteOwner {
				clearBindings()
			}
			if notifyPreempted == nil {
				cancel(cause)
				return
			}
			// 取消会让 coder 立即关掉正在读写的客户端连接，关闭帧必须先于取消发出；
			// 通知在独立协程里做，不阻塞取代它的新连接。
			notified := make(chan struct{})
			go func() {
				defer close(notified)
				notifyPreempted(idle)
			}()
			go func() {
				select {
				case <-notified:
				case <-time.After(openAIWSSessionPreemptCloseGrace):
				}
				cancel(cause)
			}()
		})
	}
	claims := &s.openaiWSSessionPreemptions.claims
	claimLock := &claims[xxhash.Sum64String(key.sessionHash)%uint64(len(claims))]
	claimLock.Lock()
	defer claimLock.Unlock()
	previousRemoteOwner, remoteClaimed := s.claimOpenAIWSSessionPreemptOwner(ctx, key, ownerToken)
	preemptedPrevious := remoteClaimed && previousRemoteOwner != "" && previousRemoteOwner != ownerToken
	cleanupLocal, hadLocalPrevious := s.openaiWSSessionPreemptions.Begin(key, func() { preempt(false) })
	preemptedPrevious = preemptedPrevious || hadLocalPrevious
	if preemptedPrevious {
		// The local predecessor can no longer write, and this process's
		// next registration cannot run until we finish clearing the old state.
		clearBindings()
	}
	stopWatch := func() {}
	if remoteClaimed {
		stopWatch = s.watchOpenAIWSSessionPreemptOwner(preemptCtx, key, ownerToken, func() { preempt(true) })
	}

	return preemptCtx, func() {
		stopWatch()
		state.whileActive(func() { state.retired = true })
		cleanupLocal()
		if remoteClaimed {
			s.releaseOpenAIWSSessionPreemptOwner(context.Background(), key, ownerToken)
		}
		cancel(nil)
	}, true, preemptedPrevious
}

func (s *OpenAIGatewayService) openAIWSSessionPreemptionCache() OpenAIWSSessionPreemptionCache {
	if s == nil || s.cache == nil {
		return nil
	}
	cache, _ := s.cache.(OpenAIWSSessionPreemptionCache)
	return cache
}

func (s *OpenAIGatewayService) claimOpenAIWSSessionPreemptOwner(ctx context.Context, key openAIWSSessionPreemptKey, ownerToken string) (string, bool) {
	cache := s.openAIWSSessionPreemptionCache()
	if cache == nil || strings.TrimSpace(ownerToken) == "" {
		return "", false
	}
	cacheCtx, cancel := context.WithTimeout(ctx, openAIWSStateStoreRedisTimeout)
	defer cancel()
	previous, err := cache.ClaimOpenAIResponsesSessionWindow(
		cacheCtx,
		key.groupID,
		openAIWSSessionPreemptCacheHash(key.apiKeyID, key.sessionHash),
		[]byte(strings.TrimSpace(ownerToken)),
		openAIWSSessionPreemptOwnerTTL,
	)
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(previous)), true
}

func (s *OpenAIGatewayService) releaseOpenAIWSSessionPreemptOwner(ctx context.Context, key openAIWSSessionPreemptKey, ownerToken string) {
	cache := s.openAIWSSessionPreemptionCache()
	if cache == nil || strings.TrimSpace(ownerToken) == "" {
		return
	}
	cacheCtx, cancel := context.WithTimeout(ctx, openAIWSStateStoreRedisTimeout)
	defer cancel()
	_, _ = cache.CompareAndDeleteOpenAIResponsesSessionWindow(
		cacheCtx,
		key.groupID,
		openAIWSSessionPreemptCacheHash(key.apiKeyID, key.sessionHash),
		[]byte(strings.TrimSpace(ownerToken)),
	)
}

func (s *OpenAIGatewayService) watchOpenAIWSSessionPreemptOwner(ctx context.Context, key openAIWSSessionPreemptKey, ownerToken string, onLost func()) func() {
	cache := s.openAIWSSessionPreemptionCache()
	if cache == nil || onLost == nil || strings.TrimSpace(ownerToken) == "" {
		return func() {}
	}
	stopCh := make(chan struct{})
	var once sync.Once
	go func() {
		ticker := time.NewTicker(openAIWSSessionPreemptWatchInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				cacheCtx, cancel := context.WithTimeout(context.Background(), openAIWSStateStoreRedisTimeout)
				owned, err := cache.CompareAndRefreshOpenAIResponsesSessionWindow(
					cacheCtx,
					key.groupID,
					openAIWSSessionPreemptCacheHash(key.apiKeyID, key.sessionHash),
					[]byte(strings.TrimSpace(ownerToken)),
					openAIWSSessionPreemptOwnerTTL,
				)
				cancel()
				if err == nil && !owned {
					onLost()
					return
				}
			}
		}
	}()
	return func() { once.Do(func() { close(stopCh) }) }
}

func isOpenAIWSSessionPreempted(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	if state := openAIWSIngressOwner(ctx); state != nil && state.preempted.Load() {
		return true
	}
	return errors.Is(context.Cause(ctx), errOpenAIWSSessionPreempted)
}

func IsOpenAIWSSessionPreemptedError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errOpenAIWSSessionPreempted) {
		return true
	}
	var fallbackErr *openAIWSFallbackError
	return errors.As(err, &fallbackErr) && fallbackErr != nil && strings.TrimPrefix(strings.TrimSpace(fallbackErr.Reason), "prewarm_") == "session_preempted"
}
