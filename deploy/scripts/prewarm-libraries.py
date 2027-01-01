#!/usr/bin/env python3
"""Pre-warm precompiled third-party library caches and heavy screen/WiFi dynamic PCHs.

Submits minimal `no_cache=true` jobs through the local ACBE API so all cached `.o`, `.a`,
and `.h.gch` artifacts under `$ACBE_BASE_DIR/precompiled-cores/fastpath-runtime/` use the
exact production content-addressed cache keys. Safe to re-run (skips already cached libs
unless `--force` is passed).
"""
import argparse
import concurrent.futures
import glob
import http.cookiejar
import json
import os
import re
import sys
import threading
import time
import urllib.error
import urllib.request

SOURCE_EXTS = {".c", ".cpp", ".cc", ".cxx", ".s"}

# Libraries known to require legacy AVR headers or incompatible with ESP-IDF v6.1 (ESP32 4.0.0).
SKIP_ON_ESP32 = {
    "fastled",       # FastLED@3.7.8 requires ESP-IDF 5.x RMT (works on 3.3.13, fails on 4.0.0)
    "ledcontrol",    # Legacy AVR library
    "esp32encoder",  # Older PCNT API (works on 3.3.13, fails on 4.0.0)
    "mstimer2",      # AVR-only timer registers
    "pinchangeinterrupt",  # AVR-only avr/io.h
    "softpwm",       # AVR-only avr/io.h
    "softwarewire",  # AVR-only port register pointer types
    "tm1650",        # Legacy avr/pgmspace.h include
    "timerone",      # AVR-only timer1 registers
    "firmata",       # Boards.h lacks ESP32-S3/C3/C5/C6 board abstraction
    "blinker",       # Legacy BlinkerUpdater.cpp includes removed esp_spi_flash.h on IDF v6.1
}

# Subset of SKIP_ON_ESP32 that compiles cleanly on ESP32 Core 3.x (ESP-IDF 5.x).
ALLOW_ON_ESP32_CORE3 = {
    "fastled",
    "esp32encoder",
}

# Libraries requiring user-defined compile-time macros or >100-file slow fallbacks;
# skipped during default batch prewarm unless --include-slow.
SKIP_SLOW_DEFAULT = {
    "blynk",                              # requires user-defined BLYNK_TEMPLATE_ID before sketch compile
    "blinker",                            # requires BLINKER_BLE/BLINKER_SERIAL mode macro
    "irremoteesp8266",                    # 100+ protocol .cpp files (compiles on demand; slow batch warmup)
    "adafruit_motor_shield_v2_library",   # utility/ subdir triggers slow fallback on ESP32
}

# Libraries targeting ESP32 explicitly that shouldn't be attempted on AVR Uno.
SKIP_ON_AVR = {
    "esp32servo",
    "nimble-arduino",
    "asynctcp",
    "async_tcp",
    "espasyncwebserver",
    "esp_async_webserver",
    "websockets",
    "blynk",
    "blynkncpdriver",
    "arduinohttpclient",
    "thinger.io",
    "wifimanager",
    "pubsubclient",
    "esp32time",
    "esp32analogwrite",
    "esp32encoder",
    "arduinomqttclient",
    "mqtt",
    "ntpclient",
    "telegrambot",
    "universaltgrambot",
    "esp32-twai-can",
    "irremoteesp8266",
    "painless_mesh",
    "tft_espi",
}

# Official Arduino libraries whose `architectures=` omits `avr` (lists megaavr/samd/mbed)
# yet compile and link cleanly on AVR Uno (ESP32 fails on missing SERIAL_PORT_HARDWARE).
ALLOW_OFFICIAL_ON_AVR = {
    "arduinors485",
    "arduinomodbus",
}

# Legacy `architectures=avr` libraries widely used cross-platform on ESP32.
ALLOW_AVR_LEGACY_ON_ESP32 = {
    "liquidcrystal_i2c",
    "liquidcrystal i2c",
}

# Preferred minimal #include header overrides when a library has multiple top-level headers.
HEADER_OVERRIDES = {
    "u8g2": "U8g2lib.h",
    "adafruit_gfx_library": "Adafruit_GFX.h",
    "adafruit_ssd1306": "Adafruit_SSD1306.h",
    "adafruit_st7735_and_st7789_library": "Adafruit_ST7735.h",
    "adafruit_ili9341": "Adafruit_ILI9341.h",
    "adafruit_sh110x": "Adafruit_SH110X.h",
    "adafruit_bme280_library": "Adafruit_BME280.h",
    "adafruit_bmp280_library": "Adafruit_BMP280.h",
    "adafruit_mpu6050": "Adafruit_MPU6050.h",
    "adafruit_unified_sensor": "Adafruit_Sensor.h",
    "adafruit_busio": "Adafruit_I2CDevice.h",
    "adafruit_neopixel": "Adafruit_NeoPixel.h",
    "dht_sensor_library": "DHT.h",
    "dallastemperature": "DallasTemperature.h",
    "onewire": "OneWire.h",
    "arduinojson": "ArduinoJson.h",
    "irremote": "IRremote.hpp",
    "nimble-arduino": "NimBLEDevice.h",
    "rf24": "RF24.h",
    "rtclib": "RTClib.h",
    "blynk": "BlynkSimpleEsp32.h",
    "pubsubclient": "PubSubClient.h",
    "md_parola": "MD_Parola.h",
    "md_max72xx": "MD_MAX72xx.h",
    "websockets": "WebSocketsClient.h",
    "liquidcrystal_i2c": "LiquidCrystal_I2C.h",
    "esp32servo": "ESP32Servo.h",
    "servo": "Servo.h",
    "fastled": "FastLED.h",
    "taskscheduler": "TaskScheduler.h",
    "modbus-esp8266": "ModbusRTU.h",
    "modbusrtuslave": "ModbusRTUSlave.h",
    "espsoftwareserial": "SoftwareSerial.h",
    "mcp_can": "mcp_can.h",
    "esp32-twai-can": "ESP32-TWAI-CAN.hpp",
    "autowp-mcp2515": "mcp2515.h",
    "crc": "CRC16.h",
    "serialtransfer": "SerialTransfer.h",
    "arduinors485": "ArduinoRS485.h",
    "arduinomodbus": "ArduinoModbus.h",
    "adafruit_adxl345": "Adafruit_ADXL345_U.h",
    "adafruit_bmp085_library": "Adafruit_BMP085.h",
    "adafruit_fona_library": "Adafruit_FONA.h",
    "adafruit_fingerprint_sensor_library": "Adafruit_Fingerprint.h",
    "adafruit_gps_library": "Adafruit_GPS.h",
    "adafruit_htu21df_library": "Adafruit_HTU21DF.h",
    "adafruit_led_backpack_library": "Adafruit_LEDBackpack.h",
    "adafruit_mcp23017_arduino_library": "Adafruit_MCP23X17.h",
    "adafruit_mcp9808_library": "Adafruit_MCP9808.h",
    "adafruit_mlx90614_library": "Adafruit_MLX90614.h",
    "adafruit_mpr121": "Adafruit_MPR121.h",
    "adafruit_mqtt_library": "Adafruit_MQTT.h",
    "adafruit_motor_shield_v2_library": "Adafruit_MotorShield.h",
    "adafruit_sht4x_library": "Adafruit_SHT4x.h",
    "adafruit_sleepydog_library": "Adafruit_SleepyDog.h",
    "adafruit_tcs34725": "Adafruit_TCS34725.h",
    "async_tcp": "AsyncTCP.h",
    "blinker": "Blinker.h",
    "button2": "Button2.h",
    "dfrobotdfplayermini": "DFRobotDFPlayerMini.h",
    "dfrobot_sht20": "DFRobot_SHT20.h",
    "esp_async_webserver": "ESPAsyncWebServer.h",
    "esp_rotary": "ESPRotary.h",
    "encoder": "Encoder.h",
    "ethernet": "Ethernet.h",
    "firmata": "Firmata.h",
    "gesture_paj7620": "paj7620.h",
    "irremoteesp8266": "IRremoteESP8266.h",
    "liquidcrystal": "LiquidCrystal.h",
    "max6675_library": "max6675.h",
    "mpu6050_tockn": "MPU6050_tockn.h",
    "mstimer2": "MsTimer2.h",
    "pcf8574": "PCF8574.h",
    "painless_mesh": "painlessMesh.h",
    "pinchangeinterrupt": "PinChangeInterrupt.h",
    "pulsesensor_playground": "PulseSensorPlayground.h",
    "qrcode": "qrcode.h",
    "rtc_by_makuna": "RtcDS1302.h",
    "shiftregister74hc595": "ShiftRegister74HC595.h",
    "softpwm": "SoftPWM.h",
    "softwarewire": "SoftwareWire.h",
    "sparkfun_apds9960_rgb_and_gesture_sensor": "SparkFun_APDS9960.h",
    "stepper": "Stepper.h",
    "tca9548a": "TCA9548A.h",
    "tm1637": "TM1637Display.h",
    "tm1650": "TM1650.h",
    "time": "TimeLib.h",
    "timerone": "TimerOne.h",
    "tinygsm": "TinyGsmClient.h",
    "u8g2_for_adafruit_gfx": "U8g2_for_Adafruit_GFX.h",
    "ultrasonic": "Ultrasonic.h",
    "wifimanager": "WiFiManager.h",
    "base64": "base64.hpp",
    "rc-switch": "RCSwitch.h",
    "tft_espi": "TFT_eSPI.h",
}

DEFAULT_BOARDS = [
    ("esp32s3", "esp32:esp32:esp32s3"),
    ("esp32", "esp32:esp32:esp32"),
    ("esp32c3", "esp32:esp32:esp32c3"),
    ("esp32c6", "esp32:esp32:esp32c6"),
    ("esp32s2", "esp32:esp32:esp32s2"),
    ("esp32c5", "esp32:esp32:esp32c5"),
    ("avr", "arduino:avr:uno"),
    ("avr_nano", "arduino:avr:nano"),
    ("avr_mega", "arduino:avr:mega"),
    ("avr_leonardo", "arduino:avr:leonardo"),
    ("avr_micro", "arduino:avr:micro"),
]

# Dynamic superset PCH warmup matrix (42 high-leverage PCHs ≈ 2.0-2.2 GiB/core,
# fitting comfortably inside ACBE_MAX_PCH_CACHE_MB=2560 with zero LRU eviction thrashing;
# Strict-Subset Dynamic PCH Fallback automatically reuses these single-lib PCHs to
# accelerate arbitrary unseen multi-lib combinations like U8g2+WiFi+JSON on Request #1!).
PCH_ALL_ESP32_RECIPES = [
    ("core_u8g2", "#include <U8g2lib.h>\nvoid setup(){Serial.begin(115200);}\nvoid loop(){}\n"),
    ("core_gfx", "#include <Adafruit_GFX.h>\nvoid setup(){Serial.begin(115200);}\nvoid loop(){}\n"),
    ("wifi_gfx", "#include <WiFi.h>\n#include <WebServer.h>\n#include <Adafruit_GFX.h>\nvoid setup(){Serial.begin(115200);}\nvoid loop(){}\n"),
    ("wifi_json", "#include <WiFi.h>\n#include <WebServer.h>\n#include <ArduinoJson.h>\nvoid setup(){Serial.begin(115200);}\nvoid loop(){}\n"),
    ("core_tft_espi", "#include <TFT_eSPI.h>\nvoid setup(){Serial.begin(115200);}\nvoid loop(){}\n"),
]

PCH_MAIN_ESP32_CHIPS = {"esp32", "esp32s3", "esp32c3", "esp32c6"}
PCH_MAIN_ESP32_RECIPES = [
    ("core_json", "#include <ArduinoJson.h>\nvoid setup(){Serial.begin(115200);}\nvoid loop(){}\n"),
    ("core_irremote", "#include <IRremote.hpp>\nvoid setup(){Serial.begin(115200);}\nvoid loop(){}\n"),
    ("core_ble", "#include <BLEDevice.h>\n#include <BLEServer.h>\n#include <BLEUtils.h>\n#include <BLE2902.h>\nvoid setup(){Serial.begin(115200);}\nvoid loop(){}\n"),
]

# High-frequency compile-affecting dynamic BoardOptions profiles (~0.3-1.1 MiB each).
# Pre-materializing eliminates the 60-100s first-use cold spike in classrooms.
CURATED_DYNAMIC_PROFILES = [
    ("avr_nano", "arduino:avr:nano", {"cpu": "atmega168"}),
    ("avr_mega", "arduino:avr:mega", {"cpu": "atmega1280"}),
    ("esp32", "esp32:esp32:esp32", {"PSRAM": "enabled"}),
    ("esp32", "esp32:esp32:esp32", {"CPUFreq": "80"}),
    ("esp32", "esp32:esp32:esp32", {"LoopCore": "0"}),
    ("esp32s2", "esp32:esp32:esp32s2", {"CDCOnBoot": "cdc"}),
    ("esp32s2", "esp32:esp32:esp32s2", {"PSRAM": "enabled"}),
    ("esp32s2", "esp32:esp32:esp32s2", {"CDCOnBoot": "cdc", "PSRAM": "enabled"}),
    ("esp32s3", "esp32:esp32:esp32s3", {"CDCOnBoot": "cdc"}),
    ("esp32s3", "esp32:esp32:esp32s3", {"PSRAM": "opi"}),
    ("esp32s3", "esp32:esp32:esp32s3", {"CDCOnBoot": "cdc", "PSRAM": "opi"}),
    ("esp32s3", "esp32:esp32:esp32s3", {"CDCOnBoot": "cdc", "FlashMode": "dio", "PSRAM": "opi"}),
    ("esp32s3", "esp32:esp32:esp32s3", {"PSRAM": "enabled"}),
    ("esp32s3", "esp32:esp32:esp32s3", {"CDCOnBoot": "cdc", "PSRAM": "enabled"}),
    ("esp32s3", "esp32:esp32:esp32s3", {"CDCOnBoot": "cdc", "USBMode": "default"}),
    ("esp32s3", "esp32:esp32:esp32s3", {"CPUFreq": "80"}),
    ("esp32c3", "esp32:esp32:esp32c3", {"CDCOnBoot": "cdc"}),
    ("esp32c3", "esp32:esp32:esp32c3", {"CPUFreq": "80"}),
    ("esp32c3", "esp32:esp32:esp32c3", {"CDCOnBoot": "cdc", "CPUFreq": "80"}),
    ("esp32c5", "esp32:esp32:esp32c5", {"CDCOnBoot": "cdc"}),
    ("esp32c5", "esp32:esp32:esp32c5", {"PSRAM": "enabled"}),
    ("esp32c5", "esp32:esp32:esp32c5", {"CDCOnBoot": "cdc", "PSRAM": "enabled"}),
    ("esp32c6", "esp32:esp32:esp32c6", {"CDCOnBoot": "cdc"}),
    ("esp32c6", "esp32:esp32:esp32c6", {"CPUFreq": "80"}),
]


def sanitize_token(s: str) -> str:
    c = re.sub(r"[^a-zA-Z0-9._-]+", "_", s).strip("._-")
    if not c:
        return "lib"
    return c[:32]


def parse_props(path: str) -> dict:
    out = {}
    if not os.path.isfile(path):
        return out
    with open(path, "r", encoding="utf-8", errors="ignore") as f:
        for line in f:
            line = line.strip()
            if not line or line.startswith("#") or "=" not in line:
                continue
            k, v = line.split("=", 1)
            out[k.strip().lower()] = v.strip()
    return out


def discover_user_libs(libs_root: str) -> list:
    items = []
    for d in sorted(os.listdir(libs_root)):
        full = os.path.join(libs_root, d)
        if not os.path.isdir(full) or d.startswith("."):
            continue
        props = parse_props(os.path.join(full, "library.properties"))
        src_dir = os.path.join(full, "src")
        is_v15 = os.path.isdir(src_dir)
        inc_dir = src_dir if is_v15 else full

        src_count = 0
        top_headers = []
        for root, dirs, files in os.walk(inc_dir):
            dirs[:] = [x for x in dirs if not x.startswith(".") and x not in ("examples", "extras", "src_cpp_backup")]
            if not is_v15 and root != inc_dir:
                rel = os.path.relpath(root, inc_dir).replace("\\", "/")
                if rel != "utility" and not rel.startswith("utility/"):
                    dirs[:] = []
                    continue
            for fn in sorted(files):
                ext = os.path.splitext(fn)[1].lower()
                if ext in SOURCE_EXTS:
                    src_count += 1
                if root == inc_dir and ext in (".h", ".hpp"):
                    top_headers.append(fn)

        low_dir = d.lower()
        hdr = ""
        if low_dir in HEADER_OVERRIDES and os.path.isfile(os.path.join(inc_dir, HEADER_OVERRIDES[low_dir])):
            hdr = HEADER_OVERRIDES[low_dir]
        elif props.get("includes"):
            first_inc = props["includes"].split(",")[0].strip()
            if os.path.isfile(os.path.join(inc_dir, first_inc)):
                hdr = first_inc
        if not hdr and top_headers:
            # Prefer header whose stem matches directory name or library name
            stems = {low_dir, props.get("name", "").lower().replace(" ", "_"), props.get("name", "").lower().replace(" ", "")}
            for th in top_headers:
                if os.path.splitext(th)[0].lower() in stems:
                    hdr = th
                    break
            if not hdr:
                hdr = top_headers[0]

        archs = [a.strip().lower() for a in props.get("architectures", "*").split(",") if a.strip()]
        items.append({
            "dir": d,
            "name": props.get("name", d),
            "token": sanitize_token(d),
            "header": hdr,
            "src_count": src_count,
            "archs": archs or ["*"],
        })
    return items


def is_avr_chip(chip: str) -> bool:
    return chip == "avr" or chip.startswith("avr_")


def is_compatible(lib: dict, chip: str, core_version: str = "") -> bool:
    low = lib["dir"].lower()
    low_name = lib["name"].lower()
    archs = lib["archs"]
    if is_avr_chip(chip):
        if low in SKIP_ON_AVR:
            return False
        if low in ALLOW_OFFICIAL_ON_AVR:
            return True
        return "*" in archs or "avr" in archs
    # Add nimble-arduino only on ESP32 boards that actually have Bluetooth (esp32s2 has NO BLE!)
    if chip == "esp32s2" and low == "nimble-arduino":
        return False
    # ESP32 family
    if low in SKIP_ON_ESP32:
        if not (core_version.startswith("3.") and low in ALLOW_ON_ESP32_CORE3):
            return False
    if "*" in archs or "esp32" in archs:
        return True
    if low in ALLOW_AVR_LEGACY_ON_ESP32 or low_name in ALLOW_AVR_LEGACY_ON_ESP32:
        return True
    return False


_OPENER_LOCK = threading.Lock()
_SHARED_OPENER = None


def get_http_opener(api: str, api_key: str = ""):
    global _SHARED_OPENER
    with _OPENER_LOCK:
        if _SHARED_OPENER is None:
            cj = http.cookiejar.CookieJar()
            op = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(cj))
            hdrs = {"User-Agent": "acbe-prewarm/2.0"}
            if api_key:
                hdrs["X-API-Key"] = api_key
            try:
                with op.open(urllib.request.Request(f"{api}/v1/boards", headers=hdrs), timeout=15):
                    pass
            except Exception:
                pass
            _SHARED_OPENER = op
        return _SHARED_OPENER


def submit_and_wait(
    api: str,
    fqbn: str,
    code: str,
    timeout_s: int = 210,
    board_options: dict = None,
    core_version: str = "",
    api_key: str = "",
) -> tuple:
    opener = get_http_opener(api, api_key)
    body = {
        "fqbn": fqbn,
        "files": {"sketch.ino": code},
        "no_cache": True,
    }
    if board_options:
        body["board_options"] = board_options
    if core_version:
        body["core_version"] = core_version
    payload = json.dumps(body).encode("utf-8")
    hdrs = {"Content-Type": "application/json", "User-Agent": "acbe-prewarm/2.0"}
    if api_key:
        hdrs["X-API-Key"] = api_key

    t0 = time.monotonic()
    jid = ""
    for attempt in range(12):
        req = urllib.request.Request(
            f"{api}/v1/jobs",
            data=payload,
            headers=hdrs,
            method="POST",
        )
        try:
            with opener.open(req, timeout=30) as resp:
                jid = json.loads(resp.read().decode("utf-8"))["job_id"]
                break
        except urllib.error.HTTPError as he:
            if he.code in (429, 503) and attempt + 1 < 12:
                ra = he.headers.get("Retry-After")
                delay = float(ra) if ra and ra.isdigit() else 2.5
                time.sleep(min(max(delay, 1.0), 15.0))
                continue
            return False, int((time.monotonic() - t0) * 1000), f"HTTP {he.code}: {he.read().decode('utf-8', 'ignore')[:80]}"
        except Exception as exc:
            if attempt + 1 < 4:
                time.sleep(1.5)
                continue
            return False, int((time.monotonic() - t0) * 1000), str(exc)

    deadline = t0 + timeout_s
    while time.monotonic() < deadline:
        time.sleep(0.45)
        get_hdrs = {"User-Agent": "acbe-prewarm/2.0"}
        if api_key:
            get_hdrs["X-API-Key"] = api_key
        with opener.open(urllib.request.Request(f"{api}/v1/jobs/{jid}", headers=get_hdrs), timeout=30) as resp:
            st = json.loads(resp.read().decode("utf-8"))
        status = st["status"]
        if status in ("succeeded", "failed", "cancelled"):
            return status == "succeeded", (st.get("compile_ms") or 0), (st.get("error_message") or "")
    return False, int((time.monotonic() - t0) * 1000), "client poll timeout"


def lib_already_cached(runtime_libs_dir: str, chip: str, token: str) -> bool:
    pat = os.path.join(runtime_libs_dir, f"{chip}_{token}_*", "meta.json")
    return bool(glob.glob(pat))


def load_cached_profile_fqbns(runtime_profiles_dir: str) -> set:
    out = set()
    for p in glob.glob(os.path.join(runtime_profiles_dir, "*", "profile.json")):
        try:
            with open(p, "r", encoding="utf-8") as f:
                fqbn = json.load(f).get("full_fqbn", "").strip()
            if fqbn:
                out.add(fqbn)
        except Exception:
            pass
    return out


def canonical_full_fqbn(base_fqbn: str, opts: dict) -> str:
    if not opts:
        return base_fqbn
    parts = [f"{k}={opts[k]}" for k in sorted(opts.keys())]
    return base_fqbn + ":" + ",".join(parts)


def main():
    ap = argparse.ArgumentParser(description="Pre-warm ACBE third-party libraries and heavy dynamic PCHs.")
    ap.add_argument("--api", default="http://127.0.0.1:8088", help="ACBE API base URL")
    ap.add_argument("--base-dir", default="/opt/arduino-cloud-bench", help="ACBE base dir")
    ap.add_argument("--concurrency", type=int, default=3, help="Concurrency for lightweight libs")
    ap.add_argument("--pch-concurrency", type=int, default=2, help="Concurrency for dynamic PCH generation (keep <=2 on 4G RAM)")
    ap.add_argument("--skip-libs", action="store_true", help="Skip library .o/.a pre-warming")
    ap.add_argument("--skip-pch", action="store_true", help="Skip heavy dynamic PCH pre-warming")
    ap.add_argument("--skip-profiles", action="store_true", help="Skip curated dynamic BoardOptions profile pre-warming")
    ap.add_argument("--profile-concurrency", type=int, default=2, help="Concurrency for dynamic profile materialization (keep <=2 on 4G RAM)")
    ap.add_argument("--force", action="store_true", help="Re-submit even if library cache dir exists")
    ap.add_argument("--include-slow", action="store_true", help="Also attempt slow fallback libs (RF24, MD_MAX72XX, MD_Parola, Blynk)")
    ap.add_argument("--boards", default="", help="Comma-separated chip filter (e.g. esp32,esp32s3,esp32c3)")
    ap.add_argument("--core-version", default="", help="Optional ESP32 core_version (e.g. 3.3.13 or 4.0.0)")
    ap.add_argument("--api-key", default=os.environ.get("ACBE_PREWARM_API_KEY", ""), help="Optional API key for authenticated/high-concurrency prewarm")
    args = ap.parse_args()

    libs_root = os.path.join(args.base_dir, "user", "libraries")
    rt_libs = os.path.join(args.base_dir, "precompiled-cores", "fastpath-runtime", "libs")
    rt_pch = os.path.join(args.base_dir, "precompiled-cores", "fastpath-runtime", "pch")
    rt_profiles = os.path.join(args.base_dir, "precompiled-cores", "fastpath-runtime", "profiles")

    selected_boards = DEFAULT_BOARDS
    if args.boards.strip():
        want = {x.strip().lower() for x in args.boards.split(",") if x.strip()}
        selected_boards = [(c, f) for c, f in DEFAULT_BOARDS if c in want]

    libs = discover_user_libs(libs_root)
    compiled_libs = [l for l in libs if l["src_count"] > 0 and l["header"]]
    header_only = [l for l in libs if l["src_count"] == 0]
    print(f"Discovered {len(libs)} user libraries ({len(compiled_libs)} compiled, {len(header_only)} header-only)", flush=True)

    t_start = time.monotonic()
    if not args.skip_libs:
        print("\n=== PHASE A: Pre-warming compiled libraries across boards ===", flush=True)
        for chip, fqbn in selected_boards:
            light_tasks = []
            heavy_tasks = []
            already = 0
            skipped_arch = 0
            for lib in compiled_libs:
                if not is_compatible(lib, chip, args.core_version):
                    skipped_arch += 1
                    continue
                if not args.include_slow and lib["dir"].lower() in SKIP_SLOW_DEFAULT:
                    skipped_arch += 1
                    continue
                if not args.force and lib_already_cached(rt_libs, chip, lib["token"]):
                    already += 1
                    continue
                if lib["src_count"] > 4:
                    heavy_tasks.append(lib)
                else:
                    light_tasks.append(lib)

            def warm_one(lib):
                # Prefix a harmless #define before #include during Phase A so we strictly
                # precompile tiny .o/.a library caches without generating niche .gch files;
                # Phase B cleanly builds the curated high-value Screen/WiFi/JSON PCHs.
                extra_pre = ""
                low = lib["dir"].lower()
                if low == "blynk":
                    extra_pre = '#define BLYNK_TEMPLATE_ID "TMP_WARM"\n#define BLYNK_TEMPLATE_NAME "Warm"\n'
                elif low == "blinker":
                    extra_pre = "#define BLINKER_BLE\n"
                elif low == "tinygsm":
                    extra_pre = "#define TINY_GSM_MODEM_SIM800\n"
                elif low == "md_parola":
                    extra_pre = "#include <MD_MAX72xx.h>\n"
                elif low == "adafruit_ili9341":
                    extra_pre = "#include <SPI.h>\n#include <Adafruit_GFX.h>\n"
                code = f"#define _ACBE_WARM_LIB_ONLY 1\n{extra_pre}#include <{lib['header']}>\nvoid setup() {{ Serial.begin(115200); }}\nvoid loop() {{}}\n"
                ok, ms, err = submit_and_wait(args.api, fqbn, code, timeout_s=240, core_version=args.core_version, api_key=args.api_key)
                cached_now = lib_already_cached(rt_libs, chip, lib["token"])
                return lib["dir"], ok, cached_now, ms, err

            ok_cnt = 0
            fail_list = []
            if light_tasks:
                with concurrent.futures.ThreadPoolExecutor(max_workers=max(1, args.concurrency)) as ex:
                    for name, ok, cached_now, ms, err in ex.map(warm_one, light_tasks):
                        if ok or cached_now:
                            ok_cnt += 1
                        else:
                            fail_list.append((name, err[:70]))
            # Warm heavy multi-file libs sequentially so each gets full 3-way parallel CPUQuota cleanly.
            for lib in heavy_tasks:
                name, ok, cached_now, ms, err = warm_one(lib)
                tag = "OK" if (ok or cached_now) else "FAIL"
                print(f"  [{chip}] heavy {name} ({lib['src_count']} files): {tag} ({ms/1000:.1f}s){' ' + err[:60] if tag == 'FAIL' else ''}", flush=True)
                if ok or cached_now:
                    ok_cnt += 1
                else:
                    fail_list.append((name, err[:70]))

            print(
                f"[{chip:7s}] already={already:2d} warmed_now={ok_cnt:2d} skipped_arch={skipped_arch:2d} failed={len(fail_list):2d}"
                + (f" ({[x[0] for x in fail_list]})" if fail_list else ""),
                flush=True,
            )

    if not args.skip_pch:
        print("\n=== PHASE B: Pre-warming heavy Screen / WiFi / JSON / IR dynamic PCHs ===", flush=True)
        pch_jobs = []
        # Warm secondary boards first and flagship boards (esp32, esp32s3) last so LRU always
        # retains the highest-traffic classroom boards hottest under tight disk caps.
        for chip, fqbn in reversed(selected_boards):
            if is_avr_chip(chip):
                continue
            recipes = list(PCH_ALL_ESP32_RECIPES)
            if chip in PCH_MAIN_ESP32_CHIPS:
                recipes.extend(PCH_MAIN_ESP32_RECIPES)
            for label, code in recipes:
                pch_jobs.append((chip, fqbn, label, code))

        def warm_pch(item):
            chip, fqbn, label, code = item
            ok, ms, err = submit_and_wait(args.api, fqbn, code, timeout_s=240, core_version=args.core_version, api_key=args.api_key)
            return chip, label, ok, ms, err

        with concurrent.futures.ThreadPoolExecutor(max_workers=max(1, args.pch_concurrency)) as ex:
            for chip, label, ok, ms, err in ex.map(warm_pch, pch_jobs):
                print(f"  [{chip:7s}] pch:{label:15s} ok={ok} ({ms/1000:.1f}s){' err='+err[:60] if not ok else ''}", flush=True)

    if not args.skip_profiles:
        print("\n=== PHASE C: Pre-materializing curated dynamic BoardOptions profiles ===", flush=True)
        selected_chips = {c for c, _ in selected_boards}
        existing_fqbns = set() if args.force else load_cached_profile_fqbns(rt_profiles)
        prof_tasks = []
        skipped_prof = 0
        for chip, fqbn, opts in CURATED_DYNAMIC_PROFILES:
            if chip not in selected_chips:
                continue
            full = canonical_full_fqbn(fqbn, opts)
            if full in existing_fqbns:
                skipped_prof += 1
                continue
            prof_tasks.append((chip, fqbn, opts, full))
        print(f"  profiles: already={skipped_prof} to_warm={len(prof_tasks)}", flush=True)

        minimal_code = "void setup(){Serial.begin(115200);}\nvoid loop(){delay(100);}\n"

        def warm_prof(item):
            chip, fqbn, opts, full = item
            ok, ms, err = submit_and_wait(args.api, fqbn, minimal_code, timeout_s=240, board_options=opts, core_version=args.core_version, api_key=args.api_key)
            return chip, full, ok, ms, err

        with concurrent.futures.ThreadPoolExecutor(max_workers=max(1, args.profile_concurrency)) as ex:
            for chip, full, ok, ms, err in ex.map(warm_prof, prof_tasks):
                print(f"  [{chip:8s}] profile {full}: {'OK' if ok else 'FAIL'} ({ms/1000:.1f}s){' err='+err[:70] if not ok else ''}", flush=True)

    # Wait cleanly until the worker's background FIFO dynamic-PCH queue drains (detecting both
    # active /dev/shm/arduino-jobs/**/pch-* builds and .stage_* atomic renames).
    if not args.skip_pch:
        idle_ticks = 0
        last_cnt = len(glob.glob(os.path.join(rt_pch, "*", "combo.h.gch")))
        print(f"  waiting for background FIFO PCH queue to drain (currently {last_cnt} PCHs on disk)...", flush=True)
        for _ in range(360):
            active_tmp = glob.glob("/dev/shm/arduino-jobs/pch-*") + glob.glob("/dev/shm/arduino-jobs/*/pch-*")
            stages = glob.glob(os.path.join(rt_pch, ".stage_*"))
            cur_cnt = len(glob.glob(os.path.join(rt_pch, "*", "combo.h.gch")))
            if cur_cnt != last_cnt:
                print(f"    ... PCHs landed: {cur_cnt}", flush=True)
                last_cnt = cur_cnt
                idle_ticks = 0
            elif active_tmp or stages:
                idle_ticks = 0
            else:
                idle_ticks += 1
                if idle_ticks >= 4:
                    break
            time.sleep(2)

    lib_dirs = len(glob.glob(os.path.join(rt_libs, "*", "meta.json")))
    pch_dirs = len(glob.glob(os.path.join(rt_pch, "*", "combo.h.gch")))
    prof_dirs = len(glob.glob(os.path.join(rt_profiles, "*", "profile.json")))
    print(f"\nPREWARM_DONE in {time.monotonic()-t_start:.1f}s | cached_libs={lib_dirs} | cached_pchs={pch_dirs} | dyn_profiles={prof_dirs}", flush=True)


if __name__ == "__main__":
    main()
