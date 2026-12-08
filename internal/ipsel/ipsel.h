#ifndef NET_SWIGGER_IPSEL_H
#define NET_SWIGGER_IPSEL_H
#include <stddef.h>
#include <stdint.h>

#if defined(_WIN32) && !defined(IPSEL_STATIC)
#define IPSEL_API __declspec(dllimport)
#else
#define IPSEL_API
#endif

#ifdef __cplusplus
extern "C" {
#endif

typedef struct ipsel_handle ipsel_handle_t;

enum ipsel_category {
    IPSEL_RESIDENTIAL = 1,       /* High-quality residential candidate. */
    IPSEL_MOBILE = 2,            /* High-quality mobile network candidate. */
    IPSEL_UNVERIFIED = 3,        /* Residential/mobile, quality unresolved. */
    IPSEL_LOW_QUALITY = 4,       /* Datacenter, proxy/VPN, or adverse risk. */
    IPSEL_INSUFFICIENT = 5,
    IPSEL_INVALID = 6           /* Malformed, IPv6, private/special IPv4. */
};
enum ipsel_network {
    IPSEL_NETWORK_UNKNOWN = 0,
    IPSEL_NETWORK_RESIDENTIAL = 1,
    IPSEL_NETWORK_MOBILE = 2,
    IPSEL_NETWORK_OTHER = 3,
    IPSEL_NETWORK_CONFLICT = 4
};
enum ipsel_flags {
    IPSEL_FROM_CACHE = 1,
    IPSEL_STALE_CACHE = 2,
    IPSEL_DEGRADED = 4,
    IPSEL_QUOTA_EXHAUSTED = 8,
    IPSEL_NETWORK_ERROR = 16,
    IPSEL_OFFLINE_UNAVAILABLE = 32,
    IPSEL_OFFLINE_OLD = 64,
    IPSEL_INCOMPLETE = 128,
    IPSEL_PROVIDER_ERROR = 256
};
enum ipsel_sources {
    IPSEL_SOURCE_OPENASN = 1,
    IPSEL_SOURCE_IP_API = 2,
    IPSEL_SOURCE_IPAPI = 4,
    IPSEL_SOURCE_PROXYCHECK = 8
};

/* Frozen v1 layout: 312 bytes, fixed-width fields, UTF-8 NUL-terminated text.
 * checked_at is Unix UTC seconds. A stale fallback preserves its original time.
 * retry_after_seconds is a hint, not a guarantee of remote quota recovery.
 * No memory in a result needs to be freed by the caller. */
typedef struct ipsel_result_v1 {
    uint32_t category;
    uint32_t network;
    uint32_t flags;
    uint32_t sources;
    int64_t checked_at;
    int64_t cache_age_seconds;
    int64_t retry_after_seconds;
    char ip[16];
    char reason[256];
} ipsel_result_v1;

IPSEL_API const char *ipsel_version(void);
/* Thread-local; valid until the next ipsel API call on the same thread. */
IPSEL_API const char *ipsel_last_error(void);
/* config_json: NULL for defaults, otherwise a UTF-8 JSON object. Copied at creation.
 * Example: {"cache_dir":"/path/to/cache","ipapi_key":"...","proxycheck_key":"..."}
 * Returns 0 on success, -1 for API/config/I/O errors, -2 for contained Rust panic.
 * Provider outages/quotas and invalid IPs are returned as categories, not -1. */
IPSEL_API int32_t ipsel_create(const char *config_json, ipsel_handle_t **out);
/* Calls on one handle are serialized. Different handles may run concurrently.
 * Do not destroy a handle while another thread is using it. NULL is accepted. */
IPSEL_API void ipsel_destroy(ipsel_handle_t *handle);
IPSEL_API int32_t ipsel_select(ipsel_handle_t *handle, const char *ip, ipsel_result_v1 *out);
/* Synchronous. Preserves input order and duplicates; deduplicates network calls.
 * Checks all cache misses before refreshing stale entries. Maximum count: 100000.
 * count=0 accepts NULL arrays. On -1/-2, output remains untouched. */
IPSEL_API int32_t ipsel_select_many(ipsel_handle_t *handle, const char *const *ips,
                                  size_t count, ipsel_result_v1 *out);
/* Select one exit from 1..100000 inputs; out_index is its zero-based input index.
 * Prefer fresh cached 1/2 first. Otherwise process uncached before stale IPs,
 * in input order within each group. Prefilter in ip-api batches of up to 100,
 * then complete risk checks one IP at a time. Stop at the first category 1/2;
 * do not start later risk checks or prefilter batches. Already-sent HTTP calls
 * are not cancelled. With no 1/2, return the lowest category, first input on a
 * tie. All-invalid input returns category 6. Duplicate IPs are checked once.
 * Both outputs remain untouched on -1/-2. Existing v1 functions are unchanged. */
IPSEL_API int32_t ipsel_select_best(ipsel_handle_t *handle, const char *const *ips,
                                  size_t count, size_t *out_index, ipsel_result_v1 *out);
/* Clears evidence/decisions, preserving API budget/cooldown state. */
IPSEL_API int32_t ipsel_clear_cache(ipsel_handle_t *handle);

#ifdef __cplusplus
}
static_assert(sizeof(ipsel_result_v1) == 312, "ipsel ABI layout mismatch");
#else
#if defined(__STDC_VERSION__) && __STDC_VERSION__ >= 201112L
_Static_assert(sizeof(ipsel_result_v1) == 312, "ipsel ABI layout mismatch");
#endif
#endif
#endif
