// Curated classroom templates covering all 7 boards, multi-file projects, and preinstalled libraries.

export const TEMPLATES = [
  {
    id: 'serial_heartbeat',
    name: '串口心跳 · 通用入门',
    fqbn: 'esp32:esp32:esp32s3',
    options: {},
    files: {
      'sketch.ino': `unsigned long tickCount = 0;

void setup() {
  Serial.begin(115200);
}

void loop() {
  Serial.print("Tick #");
  Serial.println(++tickCount);
  delay(1000);
}
`,
    },
  },
  {
    id: 'bluepill_blink',
    name: 'Blue Pill 板载灯闪烁 · PC13（测试中）',
    fqbn: 'STMicroelectronics:stm32:GenF1',
    options: {},
    files: {
      'sketch.ino': `void setup() { pinMode(PC13, OUTPUT); }
void loop() {
  digitalWrite(PC13, LOW);
  delay(250);
  digitalWrite(PC13, HIGH);
  delay(750);
}
`,
    },
  },
  {
    id: 'esp32_wifi_webserver',
    name: 'ESP32 WiFi + WebServer',
    fqbn: 'esp32:esp32:esp32s3',
    options: {},
    files: {
      'sketch.ino': `#include <WiFi.h>
#include <WebServer.h>

const char* SSID = "Classroom_WiFi";
const char* PASS = "12345678";

WebServer server(80);
unsigned long bootCount = 0;

void handleRoot() {
  String html = "<h1>CK Arduino Studio · ESP32 Live</h1>";
  html += "<p>Uptime: " + String(millis() / 1000) + "s</p>";
  html += "<p>Free Heap: " + String(ESP.getFreeHeap()) + " B</p>";
  server.send(200, "text/html", html);
}

void setup() {
  Serial.begin(115200);
  delay(200);
  Serial.println("[Boot] Starting ESP32 WebServer...");
  WiFi.mode(WIFI_STA);
  WiFi.begin(SSID, PASS);
  server.on("/", handleRoot);
  server.begin();
  Serial.println("[Ready] WebServer initialized on port 80.");
}

void loop() {
  server.handleClient();
  if (millis() / 2000 != bootCount) {
    bootCount = millis() / 2000;
    Serial.printf("[Heartbeat] uptime=%lus heap=%u B\\n", millis() / 1000, ESP.getFreeHeap());
  }
}
`,
    },
  },
  {
    id: 'uno_blink_serial',
    name: 'Arduino Uno 闪灯 + 串口监控',
    fqbn: 'arduino:avr:uno',
    options: {},
    files: {
      'sketch.ino': `// Arduino Uno (ATmega328P) — 闪灯与串口心跳演示
const int LED_PIN = LED_BUILTIN;
unsigned long counter = 0;

void setup() {
  pinMode(LED_PIN, OUTPUT);
  Serial.begin(115200);
  Serial.println(F("Arduino Uno Cloud Build Ready!"));
}

void loop() {
  digitalWrite(LED_PIN, HIGH);
  delay(500);
  digitalWrite(LED_PIN, LOW);
  delay(500);
  counter++;
  Serial.print(F("Tick #"));
  Serial.println(counter);
}
`,
    },
  },
  {
    id: 'esp32_iot_json_mqtt',
    name: 'ESP32 物联网（ArduinoJson + MQTT + DHT22）',
    fqbn: 'esp32:esp32:esp32c3',
    options: { CDCOnBoot: 'cdc' },
    files: {
      'sketch.ino': `#include <WiFi.h>
#include <ArduinoJson.h>
#include <PubSubClient.h>
#include <DHT.h>

#define DHT_PIN 4
#define DHT_TYPE DHT22

DHT dht(DHT_PIN, DHT_TYPE);
WiFiClient wifiClient;
PubSubClient mqtt(wifiClient);
unsigned long lastPub = 0;

void setup() {
  Serial.begin(115200);
  dht.begin();
  mqtt.setServer("broker.emqx.io", 1883);
  Serial.println("[IoT] ESP32-C3 JSON + MQTT + DHT22 Ready");
}

void loop() {
  if (millis() - lastPub >= 2000) {
    lastPub = millis();
    float temp = dht.readTemperature();
    float hum = dht.readHumidity();

    JsonDocument doc;
    doc["chip"] = "esp32c3";
    doc["uptime_ms"] = millis();
    doc["temp_c"] = isnan(temp) ? 25.0 : temp;
    doc["humidity"] = isnan(hum) ? 50.0 : hum;

    String payload;
    serializeJson(doc, payload);
    Serial.println(payload);
    if (mqtt.connected()) {
      mqtt.publish("classroom/sensor/demo", payload.c_str());
    }
  }
  mqtt.loop();
}
`,
    },
  },
  {
    id: 'esp32s3_n16r8_rgb',
    name: 'ESP32-S3 N16R8（OPI PSRAM + 板载 RGB 彩灯）',
    fqbn: 'esp32:esp32:esp32s3',
    options: {
      FlashSize: '16M',
      PartitionScheme: 'app3M_fat9M_16MB',
      PSRAM: 'opi',
      CDCOnBoot: 'cdc',
    },
    files: {
      'sketch.ino': `#include <Adafruit_NeoPixel.h>

#define RGB_PIN 48
Adafruit_NeoPixel rgb(1, RGB_PIN, NEO_GRB + NEO_KHZ800);
uint16_t hue = 0;

void setup() {
  Serial.begin(115200);
  delay(400);
  rgb.begin();
  rgb.setBrightness(40);
  Serial.printf("ESP32-S3 Flash: %u MB | PSRAM: %u KB\\n",
                ESP.getFlashChipSize() / (1024 * 1024),
                ESP.getPsramSize() / 1024);
}

void loop() {
  uint32_t color = rgb.gamma32(rgb.ColorHSV(hue));
  rgb.setPixelColor(0, color);
  rgb.show();
  hue += 256;
  delay(20);
}
`,
    },
  },
  {
    id: 'esp32_oled_ds18b20',
    name: 'ESP32 OLED 显示屏 + DS18B20 温度传感器',
    fqbn: 'esp32:esp32:esp32',
    options: { PartitionScheme: 'huge_app' },
    files: {
      'sketch.ino': `#include <Wire.h>
#include <OneWire.h>
#include <DallasTemperature.h>
#include <Adafruit_GFX.h>
#include <Adafruit_SSD1306.h>

#define ONE_WIRE_BUS 4
OneWire oneWire(ONE_WIRE_BUS);
DallasTemperature sensors(&oneWire);
Adafruit_SSD1306 oled(128, 64, &Wire, -1);

void setup() {
  Serial.begin(115200);
  sensors.begin();
  if (oled.begin(SSD1306_SWITCHCAPVCC, 0x3C)) {
    oled.clearDisplay();
    oled.setTextColor(SSD1306_WHITE);
    oled.setTextSize(1);
    oled.setCursor(0, 0);
    oled.println("Cloud Build Ready");
    oled.display();
  }
}

void loop() {
  sensors.requestTemperatures();
  float t = sensors.getTempCByIndex(0);
  Serial.printf("DS18B20 Temp: %.2f C\\n", t);
  oled.clearDisplay();
  oled.setCursor(0, 12);
  oled.setTextSize(2);
  oled.printf("%.1f C", t);
  oled.display();
  delay(1000);
}
`,
    },
  },
  {
    id: 'esp32_iram_neopixel_isr',
    name: 'ESP32-S3 硬件中断 + NeoPixel 彩灯',
    fqbn: 'esp32:esp32:esp32s3',
    options: {},
    files: {
      'sketch.ino': `#include <Adafruit_NeoPixel.h>

#define LED_PIN 48
#define BTN_PIN 0
Adafruit_NeoPixel rgb(1, LED_PIN, NEO_GRB + NEO_KHZ800);
DRAM_ATTR static const uint16_t hueTable[4] = {0, 16384, 32768, 49152};
volatile uint32_t btnCount = 0;

void IRAM_ATTR onButtonPress() {
  btnCount++;
}

void setup() {
  Serial.begin(115200);
  pinMode(BTN_PIN, INPUT_PULLUP);
  attachInterrupt(BTN_PIN, onButtonPress, FALLING);
  rgb.begin();
  rgb.setBrightness(48);
  Serial.println("[A13] IRAM_ATTR + DRAM_ATTR + NeoPixel Ready!");
}

void loop() {
  uint16_t baseHue = hueTable[btnCount & 3];
  uint32_t color = rgb.gamma32(rgb.ColorHSV(baseHue + (millis() * 12)));
  rgb.setPixelColor(0, color);
  rgb.show();
  delay(20);
}
`,
    },
  },
  {
    id: 'esp32_u8g2_bme280',
    name: 'ESP32-C3 气象站（U8g2 OLED + BME280 温湿度气压）',
    fqbn: 'esp32:esp32:esp32c3',
    options: {},
    files: {
      'sketch.ino': `#include <Wire.h>
#include <U8g2lib.h>
#include <Adafruit_BME280.h>

U8G2_SSD1306_128X64_NONAME_F_HW_I2C u8g2(U8G2_R0, U8X8_PIN_NONE);
Adafruit_BME280 bme;

void setup() {
  Serial.begin(115200);
  u8g2.begin();
  bme.begin(0x76);
}

void loop() {
  float t = bme.readTemperature();
  float h = bme.readHumidity();
  float p = bme.readPressure() / 100.0f;

  u8g2.clearBuffer();
  u8g2.setFont(u8g2_font_ncenB10_tr);
  u8g2.setCursor(0, 18);
  u8g2.printf("T: %.1f C", t);
  u8g2.setCursor(0, 38);
  u8g2.printf("H: %.1f %%", h);
  u8g2.setCursor(0, 58);
  u8g2.printf("P: %.0f hPa", p);
  u8g2.sendBuffer();
  delay(1000);
}
`,
    },
  },
  {
    id: 'multifile_demo',
    name: '多文件工程示例（.ino + .h + .cpp）',
    fqbn: 'esp32:esp32:esp32c6',
    options: {},
    files: {
      'sketch.ino': `#include "math_helper.h"

void setup() {
  Serial.begin(115200);
  delay(300);
  Serial.printf("MovingAvg demo = %.2f\\n", computeScore(36, 64));
}

void loop() {
  delay(1000);
  Serial.printf("Uptime=%lu ms\\n", millis());
}
`,
      'math_helper.h': `#pragma once
float computeScore(int a, int b);
`,
      'math_helper.cpp': `#include "math_helper.h"
float computeScore(int a, int b) {
  return (a * 0.4f) + (b * 0.6f);
}
`,
    },
  },
];
