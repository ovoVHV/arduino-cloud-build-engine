#!/usr/bin/env python3
"""Idempotent ESP-IDF v6.1 (arduino-esp32 4.0.0) compatibility patch for TFT_eSPI@2.5.43.

Fixes:
1. Classic ESP32 (ESP-IDF v6.1 removed legacy SPI_HOST/HSPI_HOST/VSPI_HOST aliases and gpio_input_get).
2. ESP32-C6 & ESP32-C5 RISC-V targets routed cleanly to Processors/TFT_eSPI_ESP32_C3.{h,c}
   instead of falling through to Classic ESP32 VSPI registers.
"""
import os
import sys

TFT_DIR = sys.argv[1] if len(sys.argv) > 1 else "/opt/arduino-cloud-bench/user/libraries/TFT_eSPI"


def patch_file(rel_path: str, replacements: list, replace_all: bool = False) -> bool:
    full = os.path.join(TFT_DIR, rel_path)
    with open(full, "r", encoding="utf-8") as f:
        src = f.read()
    orig = src
    for old, new in replacements:
        if not replace_all and new in src:
            continue
        if old not in src:
            if replace_all and new in src:
                continue
            raise RuntimeError(f"patch anchor not found in {rel_path}: {old!r}")
        if replace_all:
            src = src.replace(old, new)
        else:
            src = src.replace(old, new, 1)
    if src != orig:
        with open(full, "w", encoding="utf-8") as f:
            f.write(src)
        print(f"  patched {rel_path}")
        return True
    print(f"  already patched {rel_path}")
    return False


def main():
    # 1. Route ESP32-C6 and ESP32-C5 to the RISC-V ESP32-C3 processor implementation
    patch_file("TFT_eSPI.h", [(
        "#elif defined(CONFIG_IDF_TARGET_ESP32C3)\n  #include \"Processors/TFT_eSPI_ESP32_C3.h\"",
        "#elif defined(CONFIG_IDF_TARGET_ESP32C3) || defined(CONFIG_IDF_TARGET_ESP32C6) || defined(CONFIG_IDF_TARGET_ESP32C5)\n  #include \"Processors/TFT_eSPI_ESP32_C3.h\"",
    )])

    patch_file("TFT_eSPI.cpp", [(
        "#elif defined(CONFIG_IDF_TARGET_ESP32C3)\n    #include \"Processors/TFT_eSPI_ESP32_C3.c\"",
        "#elif defined(CONFIG_IDF_TARGET_ESP32C3) || defined(CONFIG_IDF_TARGET_ESP32C6) || defined(CONFIG_IDF_TARGET_ESP32C5)\n    #include \"Processors/TFT_eSPI_ESP32_C3.c\"",
    )])

    # 2. Classic ESP32 & ESP32-S2: restore removed ESP-IDF v6.1 SPI host aliases & gpio_input_get()
    patch_file("Processors/TFT_eSPI_ESP32.h", [(
        '#include "hal/gpio_ll.h"\n',
        '#include "hal/gpio_ll.h"\n'
        '\n'
        '// ESP-IDF v5/v6 compatibility shims for legacy SPI host & GPIO input macros\n'
        '#ifndef SPI_HOST\n'
        '  #define SPI_HOST SPI1_HOST\n'
        '#endif\n'
        '#ifndef HSPI_HOST\n'
        '  #define HSPI_HOST SPI2_HOST\n'
        '#endif\n'
        '#ifndef VSPI_HOST\n'
        '  #define VSPI_HOST SPI3_HOST\n'
        '#endif\n'
        '#if !defined(gpio_input_get) && defined(GPIO_IN_REG)\n'
        '  #define gpio_input_get() REG_READ(GPIO_IN_REG)\n'
        '#endif\n',
    )])

    # 3. ESP32-S3: restore gpio_input_get() for parallel display modes on ESP-IDF v5/v6
    patch_file("Processors/TFT_eSPI_ESP32_S3.h", [(
        '#include "hal/gpio_ll.h"\n',
        '#include "hal/gpio_ll.h"\n'
        '\n'
        '#if !defined(gpio_input_get) && defined(GPIO_IN_REG)\n'
        '  #define gpio_input_get() REG_READ(GPIO_IN_REG)\n'
        '#endif\n',
    )])

    # 4. ESP32-C3/C5/C6 RISC-V processor header: include C6 & C5 in target + SPI_UPDATE guards
    patch_file("Processors/TFT_eSPI_ESP32_C3.h", [
        (
            '#include "hal/gpio_ll.h"\n',
            '#include "hal/gpio_ll.h"\n'
            '\n'
            '#if !defined(gpio_input_get) && defined(GPIO_IN_REG)\n'
            '  #define gpio_input_get() REG_READ(GPIO_IN_REG)\n'
            '#endif\n',
        ),
        (
            "#if !defined(CONFIG_IDF_TARGET_ESP32C3) && !defined(CONFIG_IDF_TARGET_ESP32S2) && !defined(CONFIG_IDF_TARGET_ESP32)",
            "#if !defined(CONFIG_IDF_TARGET_ESP32C3) && !defined(CONFIG_IDF_TARGET_ESP32C6) && !defined(CONFIG_IDF_TARGET_ESP32C5) && !defined(CONFIG_IDF_TARGET_ESP32S2) && !defined(CONFIG_IDF_TARGET_ESP32)",
        ),
        (
            "#if CONFIG_IDF_TARGET_ESP32C3",
            "#if defined(CONFIG_IDF_TARGET_ESP32C3) || defined(CONFIG_IDF_TARGET_ESP32C6) || defined(CONFIG_IDF_TARGET_ESP32C5)",
        ),
        (
            "#if defined(CONFIG_IDF_TARGET_ESP32C3) || defined(CONFIG_IDF_TARGET_ESP32S2)",
            "#if defined(CONFIG_IDF_TARGET_ESP32C3) || defined(CONFIG_IDF_TARGET_ESP32C6) || defined(CONFIG_IDF_TARGET_ESP32C5) || defined(CONFIG_IDF_TARGET_ESP32S2)",
        ),
    ])
    patch_file("Processors/TFT_eSPI_ESP32_C3.h", [
        (
            "#if !defined(CONFIG_IDF_TARGET_ESP32C3)\n",
            "#if !defined(CONFIG_IDF_TARGET_ESP32C3) && !defined(CONFIG_IDF_TARGET_ESP32C6) && !defined(CONFIG_IDF_TARGET_ESP32C5)\n",
        ),
    ], replace_all=True)

    # 5. ESP32-C3/C5/C6 RISC-V SPI2 implementation: latch SPI_MOSI_DLEN via SPI_UPDATE on C6 & C5 too
    patch_file("Processors/TFT_eSPI_ESP32_C3.c", [
        (
            "#if CONFIG_IDF_TARGET_ESP32C3\n",
            "#if defined(CONFIG_IDF_TARGET_ESP32C3) || defined(CONFIG_IDF_TARGET_ESP32C6) || defined(CONFIG_IDF_TARGET_ESP32C5)\n",
        ),
    ], replace_all=True)

    print("TFT_eSPI ESP-IDF v6.1 patch complete.")


if __name__ == "__main__":
    main()
