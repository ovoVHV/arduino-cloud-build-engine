// ESP32-C5 only. Arduino registers the external heap later than the IDF
// system init hook. Keep the original silicon workaround and its error path.
// Both calls run serially during startup, before user setup().
#ifndef ACBE_TEST
#include "sdkconfig.h"
#include "esp_heap_caps.h"
#include "esp_private/esp_psram_extram.h"
#include "esp_private/esp_psram_mspi.h"
#if !CONFIG_IDF_TARGET_ESP32C5 || CONFIG_SPIRAM_BOOT_INIT || !CONFIG_SPIRAM
#error Unexpected C5 SDK configuration
#endif
#endif
#include <stdbool.h>

extern esp_err_t __real_esp_psram_mspi_mb_init(void);
extern esp_err_t __real_esp_psram_extram_add_to_heap_allocator(void);
static bool pending;

esp_err_t __wrap_esp_psram_mspi_mb_init(void) {
    if (heap_caps_get_total_size(MALLOC_CAP_SPIRAM) == 0) {
        // Boards with no external RAM never register an external heap.
        pending = true;
        return ESP_OK;
    }
    pending = false;
    return __real_esp_psram_mspi_mb_init();
}

esp_err_t __wrap_esp_psram_extram_add_to_heap_allocator(void) {
    esp_err_t result = __real_esp_psram_extram_add_to_heap_allocator();
    if (result != ESP_OK || !pending) {
        return result;
    }
    pending = false;
    // Run immediately after registration, before Arduino enables malloc.
    // The real allocator and its diagnostics remain intact.
    return __real_esp_psram_mspi_mb_init();
}
