import { getBoardProfile } from './blocks-boards.mjs?v=5';
import { sensors } from './blocks-modules.mjs?v=1';

const num = (n) => ({ block: { type: 'math_number', fields: { NUM: n } } });
const txt = (s) => ({ block: { type: 'text', fields: { TEXT: s } } });

function wrapBlocks(blocks, variables = []) {
  // Now that the slim canvas bar sits above #blocklyDiv, keep a crisp 20px top margin.
  const minY = blocks.reduce((m, b) => (typeof b.y === 'number' && b.y < m ? b.y : m), Infinity);
  const dy = Number.isFinite(minY) && minY < 20 ? (20 - minY) : 0;
  const shifted = dy > 0 ? blocks.map((b) => (typeof b.y === 'number' ? { ...b, y: b.y + dy } : b)) : blocks;
  const out = { blocks: { languageVersion: 0, blocks: shifted } };
  if (variables.length) out.variables = variables;
  return out;
}

export function createStarterWorkspace(fqbn) {
  const p = getBoardProfile(fqbn);
  return wrapBlocks([
    {
      type: 'ck_setup',
      x: 28,
      y: 28,
      inputs: {
        DO: {
          block: {
            type: 'ck_serial_begin',
            fields: { BAUD: '115200' },
            next: {
              block: {
                type: 'ck_serial_print',
                fields: { MODE: 'println' },
                inputs: { TEXT: txt('CK Ready') },
              },
            },
          },
        },
      },
    },
    {
      type: 'ck_loop',
      x: 28,
      y: 224,
      inputs: {
        DO: {
          block: {
            type: 'ck_digital_write',
            fields: { PIN: p.ledPin, STATE: 'HIGH' },
            next: {
              block: {
                type: 'ck_delay',
                fields: { UNIT: 'ms' },
                inputs: { TIME: num(500) },
                next: {
                  block: {
                    type: 'ck_digital_write',
                    fields: { PIN: p.ledPin, STATE: 'LOW' },
                    next: {
                      block: {
                        type: 'ck_delay',
                        fields: { UNIT: 'ms' },
                        inputs: { TIME: num(500) },
                      },
                    },
                  },
                },
              },
            },
          },
        },
      },
    },
  ]);
}

function chain(...blocks) {
  return blocks.reduceRight((next, block) => ({ block: next ? { ...block, next } : block }), null);
}

function moduleExample(id, name, activity, interval = 1000) {
  return {
    id: 'lab_' + id, name, badge: '当前板型', fqbn: '',
    buildWorkspace(fqbn) {
      const { setup, loop } = activity(getBoardProfile(fqbn));
      return wrapBlocks([
        ...(setup ? [{ type: 'ck_setup', x: 28, y: 24, inputs: { DO: chain(...setup) } }] : []),
        { type: 'ck_loop', x: 28, y: setup ? (id === 'ck_oled_init' ? 218 : 182) : 24,
          inputs: { DO: chain(...loop, { type: 'ck_delay', fields: { UNIT: 'ms' }, inputs: { TIME: num(interval) } }) } },
      ]);
    },
  };
}

const serialSetup = [{ type: 'ck_serial_begin', fields: { BAUD: '115200' } }];
const print = block => ({ type: 'ck_serial_print', fields: { MODE: 'println' }, inputs: { TEXT: { block } } });

export const BLOCK_TEMPLATES = [
  {
    id: 'blk_blink_serial',
    name: '闪烁板载灯 + 串口心跳',
    badge: '全板通用',
    fqbn: '',
    buildWorkspace: (fqbn) => createStarterWorkspace(fqbn),
  },
  {
    id: 'blk_uno_servo_sweep',
    name: 'Arduino Uno 舵机往返摆动',
    badge: 'Uno',
    fqbn: 'arduino:avr:uno',
    options: {},
    buildWorkspace: () => wrapBlocks([
      {
        type: 'ck_setup',
        x: 28,
        y: 28,
        inputs: {
          DO: {
            block: {
              type: 'ck_serial_begin',
              fields: { BAUD: '115200' },
              next: {
                block: {
                  type: 'ck_serial_print',
                  fields: { MODE: 'println' },
                  inputs: { TEXT: txt('Uno Servo Ready') },
                },
              },
            },
          },
        },
      },
      {
        type: 'ck_loop',
        x: 28,
        y: 190,
        inputs: {
          DO: {
            block: {
              type: 'ck_servo_write',
              fields: { PIN: '9' },
              inputs: { ANGLE: num(30) },
              next: {
                block: {
                  type: 'ck_delay',
                  fields: { UNIT: 'ms' },
                  inputs: { TIME: num(600) },
                  next: {
                    block: {
                      type: 'ck_servo_write',
                      fields: { PIN: '9' },
                      inputs: { ANGLE: num(150) },
                      next: {
                        block: {
                          type: 'ck_delay',
                          fields: { UNIT: 'ms' },
                          inputs: { TIME: num(600) },
                        },
                      },
                    },
                  },
                },
              },
            },
          },
        },
      },
    ]),
  },
  {
    id: 'blk_uno_smart_car',
    name: '智能小车超声波避障 (L298N + HC-SR04)',
    badge: 'Uno',
    fqbn: 'arduino:avr:uno',
    options: {},
    buildWorkspace: () => wrapBlocks(
      [
        {
          type: 'ck_setup',
          x: 28,
          y: 28,
          inputs: { DO: { block: { type: 'ck_serial_begin', fields: { BAUD: '115200' } } } },
        },
        {
          type: 'ck_loop',
          x: 28,
          y: 150,
          inputs: {
            DO: {
              block: {
                type: 'variables_set',
                fields: { VAR: { id: 'v_cm' } },
                inputs: { VALUE: { block: { type: 'ck_ultrasonic_cm', fields: { TRIG: '7', ECHO: '8' } } } },
                next: {
                  block: {
                    type: 'controls_if',
                    extraState: { hasElse: true },
                    inputs: {
                      IF0: {
                        block: {
                          type: 'logic_operation',
                          fields: { OP: 'AND' },
                          inputs: {
                            A: { block: { type: 'logic_compare', fields: { OP: 'GT' }, inputs: { A: { block: { type: 'variables_get', fields: { VAR: { id: 'v_cm' } } } }, B: num(0) } } },
                            B: { block: { type: 'logic_compare', fields: { OP: 'LT' }, inputs: { A: { block: { type: 'variables_get', fields: { VAR: { id: 'v_cm' } } } }, B: num(25) } } },
                          },
                        },
                      },
                      DO0: {
                        block: {
                          type: 'ck_car_move',
                          fields: { DIR: 'right', L1: '5', L2: '6', R1: '9', R2: '10' },
                          inputs: { SPEED: num(180) },
                          next: { block: { type: 'ck_delay', fields: { UNIT: 'ms' }, inputs: { TIME: num(350) } } },
                        },
                      },
                      ELSE: {
                        block: {
                          type: 'ck_car_move',
                          fields: { DIR: 'fwd', L1: '5', L2: '6', R1: '9', R2: '10' },
                          inputs: { SPEED: num(200) },
                        },
                      },
                    },
                    next: { block: { type: 'ck_delay', fields: { UNIT: 'ms' }, inputs: { TIME: num(60) } } },
                  },
                },
              },
            },
          },
        },
      ],
      [{ name: '障碍距离', id: 'v_cm' }],
    ),
  },
  {
    id: 'blk_s3_rgb_cycle',
    name: 'ESP32-S3 板载 WS2812 三色轮播',
    badge: 'ESP32-S3',
    fqbn: 'esp32:esp32:esp32s3',
    options: { CDCOnBoot: 'cdc' },
    buildWorkspace: () => wrapBlocks([
      {
        type: 'ck_setup',
        x: 28,
        y: 28,
        inputs: {
          DO: {
            block: {
              type: 'ck_serial_begin',
              fields: { BAUD: '115200' },
              next: {
                block: {
                  type: 'ck_neopixel_init',
                  fields: { PIN: '48' },
                  inputs: { COUNT: num(1), BRIGHT: num(45) },
                },
              },
            },
          },
        },
      },
      {
        type: 'ck_loop',
        x: 28,
        y: 196,
        inputs: {
          DO: {
            block: {
              type: 'ck_neopixel_set_preset',
              fields: { COLOR: '0, 220, 255' },
              inputs: { IDX: num(0) },
              next: {
                block: {
                  type: 'ck_delay',
                  fields: { UNIT: 'ms' },
                  inputs: { TIME: num(500) },
                  next: {
                    block: {
                      type: 'ck_neopixel_set_preset',
                      fields: { COLOR: '170, 0, 255' },
                      inputs: { IDX: num(0) },
                      next: {
                        block: {
                          type: 'ck_delay',
                          fields: { UNIT: 'ms' },
                          inputs: { TIME: num(500) },
                          next: {
                            block: {
                              type: 'ck_neopixel_set_preset',
                              fields: { COLOR: '0, 220, 60' },
                              inputs: { IDX: num(0) },
                              next: {
                                block: {
                                  type: 'ck_delay',
                                  fields: { UNIT: 'ms' },
                                  inputs: { TIME: num(500) },
                                },
                              },
                            },
                          },
                        },
                      },
                    },
                  },
                },
              },
            },
          },
        },
      },
    ]),
  },
  {
    id: 'blk_ultrasonic_alarm',
    name: '超声波测距 + 蜂鸣器近距报警',
    badge: '全板通用',
    fqbn: '',
    buildWorkspace: (fqbn) => {
      const p = getBoardProfile(fqbn);
      const buzzPin = p.digitalPins[3]?.[1] || p.ledPin;
      return wrapBlocks(
        [
          {
            type: 'ck_setup',
            x: 28,
            y: 28,
            inputs: { DO: { block: { type: 'ck_serial_begin', fields: { BAUD: '115200' } } } },
          },
          {
            type: 'ck_loop',
            x: 28,
            y: 150,
            inputs: {
              DO: {
                block: {
                  type: 'variables_set',
                  fields: { VAR: { id: 'var_dist' } },
                  inputs: { VALUE: { block: { type: 'ck_ultrasonic_cm', fields: { TRIG: p.defaultTrigPin, ECHO: p.defaultEchoPin } } } },
                  next: {
                    block: {
                      type: 'ck_serial_print',
                      fields: { MODE: 'println' },
                      inputs: { TEXT: { block: { type: 'ck_text_join', inputs: { A: txt('距离(cm): '), B: { block: { type: 'variables_get', fields: { VAR: { id: 'var_dist' } } } } } } } },
                      next: {
                        block: {
                          type: 'controls_if',
                          inputs: {
                            IF0: {
                              block: {
                                type: 'logic_operation',
                                fields: { OP: 'AND' },
                                inputs: {
                                  A: { block: { type: 'logic_compare', fields: { OP: 'GT' }, inputs: { A: { block: { type: 'variables_get', fields: { VAR: { id: 'var_dist' } } } }, B: num(0) } } },
                                  B: { block: { type: 'logic_compare', fields: { OP: 'LT' }, inputs: { A: { block: { type: 'variables_get', fields: { VAR: { id: 'var_dist' } } } }, B: num(20) } } },
                                },
                              },
                            },
                            DO0: { block: { type: 'ck_tone', fields: { PIN: buzzPin }, inputs: { FREQ: num(880), DUR: num(150) } } },
                          },
                          next: { block: { type: 'ck_delay', fields: { UNIT: 'ms' }, inputs: { TIME: num(300) } } },
                        },
                      },
                    },
                  },
                },
              },
            },
          },
        ],
        [{ name: '距离', id: 'var_dist' }],
      );
    },
  },
  {
    id: 'blk_ir_remote_led',
    name: '红外遥控开关灯 (IRremote)',
    badge: '全板通用',
    fqbn: '',
    buildWorkspace: (fqbn) => {
      const p = getBoardProfile(fqbn);
      return wrapBlocks(
        [
          {
            type: 'ck_setup',
            x: 28,
            y: 28,
            inputs: {
              DO: {
                block: {
                  type: 'ck_serial_begin',
                  fields: { BAUD: '115200' },
                  next: { block: { type: 'ck_ir_recv_init', fields: { PIN: p.defaultDhtPin } } },
                },
              },
            },
          },
          {
            type: 'ck_loop',
            x: 28,
            y: 190,
            inputs: {
              DO: {
                block: {
                  type: 'controls_if',
                  inputs: {
                    IF0: { block: { type: 'ck_ir_recv_available' } },
                    DO0: {
                      block: {
                        type: 'variables_set',
                        fields: { VAR: { id: 'v_ir' } },
                        inputs: { VALUE: { block: { type: 'ck_ir_recv_code', fields: { KIND: 'cmd' } } } },
                        next: {
                          block: {
                            type: 'ck_serial_print',
                            fields: { MODE: 'println' },
                            inputs: { TEXT: { block: { type: 'ck_text_join', inputs: { A: txt('IR Key: '), B: { block: { type: 'variables_get', fields: { VAR: { id: 'v_ir' } } } } } } } },
                            next: {
                              block: {
                                type: 'ck_pin_toggle',
                                fields: { PIN: p.ledPin },
                                next: { block: { type: 'ck_ir_recv_resume' } },
                              },
                            },
                          },
                        },
                      },
                    },
                  },
                },
              },
            },
          },
        ],
        [{ name: '按键码', id: 'v_ir' }],
      );
    },
  },
  {
    id: 'blk_tm1637_counter',
    name: 'TM1637 四位数码管倒计时/计数器',
    badge: 'Uno',
    fqbn: 'arduino:avr:uno',
    options: {},
    buildWorkspace: () => wrapBlocks(
      [
        {
          type: 'ck_setup',
          x: 28,
          y: 28,
          inputs: {
            DO: {
              block: {
                type: 'ck_tm1637_init',
                fields: { CLK: '2', DIO: '3' },
              },
            },
          },
        },
        {
          type: 'ck_loop',
          x: 28,
          y: 150,
          inputs: {
            DO: {
              block: {
                type: 'ck_tm1637_show',
                fields: { DOTS: '0' },
                inputs: { NUM: { block: { type: 'variables_get', fields: { VAR: { id: 'v_cnt' } } } } },
                next: {
                  block: {
                    type: 'math_change',
                    fields: { VAR: { id: 'v_cnt' } },
                    inputs: { DELTA: num(1) },
                    next: { block: { type: 'ck_delay', fields: { UNIT: 'ms' }, inputs: { TIME: num(1000) } } },
                  },
                },
              },
            },
          },
        },
      ],
      [{ name: '计数值', id: 'v_cnt' }],
    ),
  },
  {
    id: 'blk_dht_oled_meter',
    name: 'ESP32 温湿度 + OLED 仪表盘',
    badge: 'ESP32',
    fqbn: 'esp32:esp32:esp32',
    options: {},
    buildWorkspace: () => wrapBlocks(
      [
        {
          type: 'ck_setup',
          x: 28,
          y: 28,
          inputs: {
            DO: {
              block: {
                type: 'ck_serial_begin',
                fields: { BAUD: '115200' },
                next: { block: { type: 'ck_oled_init', fields: { ADDR: '0x3C' } } },
              },
            },
          },
        },
        {
          type: 'ck_loop',
          x: 28,
          y: 190,
          inputs: {
            DO: {
              block: {
                type: 'ck_every_ms',
                inputs: {
                  MS: num(2000),
                  DO: {
                    block: {
                      type: 'variables_set',
                      fields: { VAR: { id: 'var_temp' } },
                      inputs: { VALUE: { block: { type: 'ck_dht_read', fields: { MODEL: 'DHT22', PIN: '4', METRIC: 'temp' } } } },
                      next: {
                        block: {
                          type: 'variables_set',
                          fields: { VAR: { id: 'var_hum' } },
                          inputs: { VALUE: { block: { type: 'ck_dht_read', fields: { MODEL: 'DHT22', PIN: '4', METRIC: 'hum' } } } },
                          next: {
                            block: {
                              type: 'ck_oled_clear',
                              next: {
                                block: {
                                  type: 'ck_oled_text',
                                  fields: { SIZE: '2' },
                                  inputs: { X: num(0), Y: num(6), TEXT: { block: { type: 'ck_text_join', inputs: { A: txt('T: '), B: { block: { type: 'variables_get', fields: { VAR: { id: 'var_temp' } } } } } } } },
                                  next: {
                                    block: {
                                      type: 'ck_oled_text',
                                      fields: { SIZE: '2' },
                                      inputs: { X: num(0), Y: num(34), TEXT: { block: { type: 'ck_text_join', inputs: { A: txt('H: '), B: { block: { type: 'variables_get', fields: { VAR: { id: 'var_hum' } } } } } } } },
                                      next: { block: { type: 'ck_oled_show' } },
                                    },
                                  },
                                },
                              },
                            },
                          },
                        },
                      },
                    },
                  },
                },
              },
            },
          },
        },
      ],
      [{ name: '温度', id: 'var_temp' }, { name: '湿度', id: 'var_hum' }],
    ),
  },
  {
    id: 'blk_esp32_web_led',
    name: 'ESP32 手机热点网页控灯',
    badge: 'ESP32',
    fqbn: 'esp32:esp32:esp32',
    options: {},
    buildWorkspace: () => wrapBlocks([
      {
        type: 'ck_setup',
        x: 28,
        y: 28,
        inputs: {
          DO: {
            block: {
              type: 'ck_serial_begin',
              fields: { BAUD: '115200' },
              next: { block: { type: 'ck_wifi_ap', inputs: { SSID: txt('CK-LED-Control'), PASS: txt('12345678') } } },
            },
          },
        },
      },
      {
        type: 'ck_webserver_route',
        x: 28,
        y: 196,
        fields: { ROUTE: '/' },
        inputs: { RESP: txt('<h2>ESP32 控制面板</h2><p><a href="/on">开灯</a> | <a href="/off">关灯</a></p>') },
      },
      {
        type: 'ck_webserver_route',
        x: 28,
        y: 340,
        fields: { ROUTE: '/on' },
        inputs: {
          DO: { block: { type: 'ck_digital_write', fields: { PIN: '2', STATE: 'HIGH' } } },
          RESP: txt('<h3>LED 已打开</h3><a href="/">返回</a>'),
        },
      },
      {
        type: 'ck_webserver_route',
        x: 28,
        y: 500,
        fields: { ROUTE: '/off' },
        inputs: {
          DO: { block: { type: 'ck_digital_write', fields: { PIN: '2', STATE: 'LOW' } } },
          RESP: txt('<h3>LED 已关闭</h3><a href="/">返回</a>'),
        },
      },
    ]),
  },
  {
    id: 'blk_esp32_mqtt_iot',
    name: 'ESP32 MQTT 物联网上报与远程控灯 (JSON)',
    badge: 'ESP32',
    fqbn: 'esp32:esp32:esp32c3',
    options: { CDCOnBoot: 'cdc' },
    buildWorkspace: () => wrapBlocks([
      {
        type: 'ck_setup',
        x: 28,
        y: 28,
        inputs: {
          DO: {
            block: {
              type: 'ck_serial_begin',
              fields: { BAUD: '115200' },
              next: {
                block: {
                  type: 'ck_wifi_connect',
                  inputs: { SSID: txt('Classroom_WiFi'), PASS: txt('12345678') },
                  next: {
                    block: {
                      type: 'ck_mqtt_connect',
                      inputs: { HOST: txt('broker.emqx.io'), PORT: num(1883), CID: txt('ck-c3-demo') },
                    },
                  },
                },
              },
            },
          },
        },
      },
      {
        type: 'ck_loop',
        x: 28,
        y: 230,
        inputs: {
          DO: {
            block: {
              type: 'ck_every_ms',
              inputs: {
                MS: num(5000),
                DO: {
                  block: {
                    type: 'ck_mqtt_publish',
                    inputs: {
                      TOPIC: txt('ck/demo/env'),
                      MSG: {
                        block: {
                          type: 'ck_json_make',
                          inputs: {
                            K1: txt('temp'),
                            V1: { block: { type: 'ck_dht_read', fields: { MODEL: 'DHT22', PIN: '4', METRIC: 'temp' } } },
                            K2: txt('rssi'),
                            V2: { block: { type: 'ck_wifi_rssi' } },
                          },
                        },
                      },
                    },
                  },
                },
              },
            },
          },
        },
      },
      {
        type: 'ck_mqtt_on_msg',
        x: 28,
        y: 420,
        fields: { TOPIC: 'ck/demo/led' },
        inputs: {
          DO: {
            block: {
              type: 'controls_if',
              extraState: { hasElse: true },
              inputs: {
                IF0: {
                  block: {
                    type: 'logic_compare',
                    fields: { OP: 'EQ' },
                    inputs: { A: { block: { type: 'ck_mqtt_payload' } }, B: txt('on') },
                  },
                },
                DO0: { block: { type: 'ck_digital_write', fields: { PIN: '8', STATE: 'HIGH' } } },
                ELSE: { block: { type: 'ck_digital_write', fields: { PIN: '8', STATE: 'LOW' } } },
              },
            },
          },
        },
      },
    ]),
  },
  {
    id: 'blk_esp32_espnow',
    name: 'ESP-NOW 免路由器无线收发与遥控控灯',
    badge: 'ESP32 · 3.x',
    fqbn: 'esp32:esp32:esp32',
    options: {},
    buildWorkspace: () => wrapBlocks([
      {
        type: 'ck_setup',
        x: 28,
        y: 28,
        inputs: {
          DO: {
            block: {
              type: 'ck_serial_begin',
              fields: { BAUD: '115200' },
              next: {
                block: {
                  type: 'ck_espnow_init',
                  fields: { CH: '1' },
                  next: {
                    block: {
                      type: 'ck_serial_print',
                      fields: { MODE: 'println' },
                      inputs: {
                        TEXT: {
                          block: {
                            type: 'ck_text_join',
                            inputs: { A: txt('本机 MAC: '), B: { block: { type: 'ck_espnow_mac' } } },
                          },
                        },
                      },
                    },
                  },
                },
              },
            },
          },
        },
      },
      {
        type: 'ck_loop',
        x: 28,
        y: 240,
        inputs: {
          DO: {
            block: {
              type: 'ck_every_ms',
              inputs: {
                MS: num(2000),
                DO: {
                  block: {
                    type: 'ck_espnow_send',
                    inputs: { MAC: txt('FF:FF:FF:FF:FF:FF'), MSG: txt('PING') },
                  },
                },
              },
            },
          },
        },
      },
      {
        type: 'ck_espnow_on_recv',
        x: 28,
        y: 380,
        inputs: {
          DO: {
            block: {
              type: 'ck_serial_print',
              fields: { MODE: 'println' },
              inputs: {
                TEXT: {
                  block: {
                    type: 'ck_text_join',
                    inputs: {
                      A: { block: { type: 'ck_text_join', inputs: { A: { block: { type: 'ck_espnow_sender_mac' } }, B: txt(' -> ') } } },
                      B: { block: { type: 'ck_espnow_msg' } },
                    },
                  },
                },
              },
              next: {
                block: {
                  type: 'controls_if',
                  extraState: { hasElse: true },
                  inputs: {
                    IF0: {
                      block: {
                        type: 'logic_compare',
                        fields: { OP: 'EQ' },
                        inputs: { A: { block: { type: 'ck_espnow_msg' } }, B: txt('ON') },
                      },
                    },
                    DO0: { block: { type: 'ck_digital_write', fields: { PIN: '2', STATE: 'HIGH' } } },
                    ELSE: { block: { type: 'ck_digital_write', fields: { PIN: '2', STATE: 'LOW' } } },
                  },
                },
              },
            },
          },
        },
      },
    ]),
  },
  ...sensors.map(s => moduleExample(s.type, s.model + ' · ' + s.label, () => ({
    setup: serialSetup,
    loop: (s.metrics || [['触摸']]).map(([label], i) => print({
      type: s.type, fields: s.metrics ? { METRIC: String(i) } : { CHANNEL: '0' },
    })),
  }))),
  moduleExample('ck_kalman', '模拟输入 · 卡尔曼滤波', p => ({
    setup: serialSetup,
    loop: [print({ type: 'ck_kalman', inputs: { VALUE: { block: {
      type: 'ck_analog_read', fields: { PIN: p.analogPins[0][1] },
    } } } })],
  }), 50),
  moduleExample('ck_fastled_strip', 'FastLED · 流动彩虹', p => ({
    loop: [{ type: 'ck_fastled_strip', fields: { PIN: p.defaultRgbPin, COUNT: 8 },
      inputs: { HUE: num(0), BRIGHT: num(32) } }],
  }), 30),
  moduleExample('ck_u8x8_line', 'U8g2 · SH1106 运行计时', () => ({
    loop: [{ type: 'ck_u8x8_line', fields: { ROW: '1' }, inputs: { TEXT: txt('Uptime (ms)') } },
      { type: 'ck_u8x8_line', fields: { ROW: '3' }, inputs: { TEXT: { block: { type: 'ck_millis' } } } }],
  })),
  moduleExample('ck_oled_init', 'SH1106 · 图形与文字', () => ({
    setup: [{ type: 'ck_oled_init', fields: { DRIVER: 'SH1106' } }],
    loop: [{ type: 'ck_oled_clear' },
      { type: 'ck_oled_shape', fields: { SHAPE: 'rect' }, inputs: { A: num(2), B: num(2), C: num(124), D: num(60) } },
      { type: 'ck_oled_text', inputs: { X: num(12), Y: num(24), TEXT: txt('CK Studio') } },
      { type: 'ck_oled_show' }],
  })),
];
