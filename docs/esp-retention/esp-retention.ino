// Dedicated disposable test board only. Change to 2 for the second upload.
#define PHASE 1
#include <Preferences.h>
#include <LittleFS.h>

static const char *key = "ck-retention";
static const char *path = "/ck-retention.txt";

void setup() {
  Serial.begin(115200);
  delay(2000);
}

void loop() {
  Preferences prefs;
#if PHASE == 1
  Serial.println("TEST BOARD ONLY: type SEED to initialize NVS and LittleFS (may format filesystem)");
  if (!Serial.available() || Serial.readStringUntil('\n') != "SEED") {
    delay(1000);
    return;
  }
  if (!LittleFS.begin(true) || !prefs.begin(key, false)) {
    Serial.println("SEED FAIL");
    return;
  }
  String marker = String(esp_random(), HEX) + "-" + String(esp_random(), HEX);
  File file = LittleFS.open(path, "w");
  bool ok = file && file.print(marker) == marker.length() && prefs.putString("marker", marker) == marker.length();
  file.close();
  if (ok) Serial.println("SEEDED " + marker);
  else Serial.println("SEED FAIL");
  while (true) delay(1000);
#else
  // Read-only acceptance pass: no auto-format, repair or regeneration.
  String nvs, fs;
  if (prefs.begin(key, true)) {
    nvs = prefs.getString("marker", "");
    prefs.end();
  }
  if (LittleFS.begin(false)) {
    File file = LittleFS.open(path, "r");
    if (file) fs = file.readString();
    file.close();
  }
  Serial.println(nvs.length() && nvs == fs ? "RETAINED " + nvs : String("RETENTION FAIL"));
  delay(2000);
#endif
}
