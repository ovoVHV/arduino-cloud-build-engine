#include <Arduino.h>

#if defined(ARDUINO_ARCH_ESP32)
#include <esp_freertos_hooks.h>
#include <esp_timer.h>
#define PORT Serial0
#else
#include <avr/interrupt.h>
#define PORT Serial
#endif

// Replaced by the generator. Standard and Split-Link get identical source.
const char runTag[] = "@@TAG@@";
volatile uint32_t initializedWord = 0x1234abcdUL;
volatile uint32_t zeroWord;
volatile uint8_t constructorOrder;
volatile uint8_t interruptsSeen;
volatile uint8_t alarmsSeen;
struct Stamp {
  Stamp(uint8_t digit) {
    constructorOrder = constructorOrder * 10 + digit;
  }
};
Stamp first(1);
Stamp second(2);

#if defined(ARDUINO_ARCH_ESP32)
void ARDUINO_ISR_ATTR tickISR() {
  if (xPortInIsrContext()) interruptsSeen = 1;
#if CONFIG_IDF_TARGET_ESP32S2
  // The lean S2 base lacks esp_timer_create. Count 20 actual ISR ticks.
  static uint8_t ticks;
  if (ticks < 20 && ++ticks == 20) alarmsSeen = 1;
#endif
}
void onAlarm(void *) {
  alarmsSeen = alarmsSeen + 1;
}
#else
ISR(TIMER1_COMPA_vect) {
  TIMSK1 = 0;
  ++interruptsSeen;
  ++alarmsSeen;
}
#endif

void setup() {
  PORT.begin(115200);
  delay(500);
  PORT.print("CK BEGIN ");
  PORT.println(runTag);
  PORT.print("CK CTOR ");
  PORT.println(constructorOrder);
  PORT.print("CK DATA ");
  PORT.println(initializedWord, HEX);
  PORT.print("CK BSS ");
  PORT.println(zeroWord, HEX);
  PORT.flush();

  const unsigned long start = millis();
#if defined(ARDUINO_ARCH_ESP32)
  // Check the tick ISR separately from esp_timer's task-dispatched callback.
  esp_register_freertos_tick_hook_for_cpu(tickISR, 0);
#if !CONFIG_IDF_TARGET_ESP32S2
  esp_timer_handle_t timer = nullptr;
  esp_timer_create_args_t args = {};
  args.callback = onAlarm;
  args.name = "ck-probe";
  if (esp_timer_create(&args, &timer) == ESP_OK) {
    esp_timer_start_once(timer, 20000);
  }
#endif
#else
  noInterrupts();
  TCCR1A = 0;
  TCCR1B = 0;
  TCNT1 = 0;
  OCR1A = F_CPU / 64 / 50 - 1;
  TIFR1 = _BV(OCF1A);
  TIMSK1 = _BV(OCIE1A);
  TCCR1B = _BV(WGM12) | _BV(CS11) | _BV(CS10);
  interrupts();
#endif
  while ((!interruptsSeen || !alarmsSeen) && millis() - start < 1500) delay(1);
  delay(50);  // catch an accidentally repeating alarm
  PORT.print("CK IRQ ");
  PORT.println(interruptsSeen);
  PORT.print("CK TIMER ");
  PORT.println(alarmsSeen);
  PORT.print("CK CLOCK ");
  PORT.println(millis() - start >= 50 ? 1 : 0);
  PORT.print("CK END ");
  PORT.println(runTag);
  PORT.flush();
}

void loop() {
  delay(1000);
}
