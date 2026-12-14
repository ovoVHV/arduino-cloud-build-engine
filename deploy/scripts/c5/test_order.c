// Native call-order regression test. No simulator or hardware is needed.
#include <assert.h>
#include <stddef.h>
#define ACBE_TEST 1
#define MALLOC_CAP_SPIRAM 1024
#define ESP_OK 0
typedef int esp_err_t;
static int pool, add_error, init_error, calls;
static size_t heap_caps_get_total_size(int cap) {
    assert(cap == MALLOC_CAP_SPIRAM);
    return pool;
}
#include "psram_order.c"
esp_err_t __real_esp_psram_extram_add_to_heap_allocator(void) {
    if (!add_error) pool = 8192;
    return add_error;
}
esp_err_t __real_esp_psram_mspi_mb_init(void) {
    assert(pool > 0);
    ++calls;
    return init_error;
}
int main(void) {
    // No PSRAM: no allocation from a nonexistent heap.
    assert(__wrap_esp_psram_mspi_mb_init() == ESP_OK && calls == 0);
    add_error = 7;
    assert(__wrap_esp_psram_extram_add_to_heap_allocator() == 7 && calls == 0);
    add_error = 0;
    assert(__wrap_esp_psram_extram_add_to_heap_allocator() == ESP_OK && calls == 1);
    assert(__wrap_esp_psram_extram_add_to_heap_allocator() == ESP_OK && calls == 1);
    // Early heap registration: pass through and propagate the IDF result.
    init_error = 5;
    assert(__wrap_esp_psram_mspi_mb_init() == 5 && calls == 2);
    pool = 0;
    assert(__wrap_esp_psram_mspi_mb_init() == ESP_OK && calls == 2);
    assert(__wrap_esp_psram_extram_add_to_heap_allocator() == 5 && calls == 3);
}
