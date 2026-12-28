// Curated graphical block templates (Blockly JSON workspace serialization).
// Every template compiles cleanly on its target board via CK Arduino Studio cloud compiler.

import { getBoardProfile } from './blocks-boards.mjs?v=1';

const num = (n) => ({ block: { type: 'math_number', fields: { NUM: n } } });
const txt = (s) => ({ block: { type: 'text', fields: { TEXT: s } } });

function wrapBlocks(blocks, variables = []) {
  const out = { blocks: { languageVersion: 0, blocks } };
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
                inputs: { TEXT: txt('CK Arduino Studio 积木模式就绪!') },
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

export const BLOCK_TEMPLATES = [
  {
    id: 'blk_blink_serial',
    name: '闪烁板载灯 + 串口心跳',
    badge: '全板通用',
    fqbn: '', // keeps current board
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
            inputs: {
              DO: {
                block: {
                  type: 'ck_serial_begin',
                  fields: { BAUD: '115200' },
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
                  type: 'variables_set',
                  fields: { VAR: { id: 'var_dist' } },
                  inputs: {
                    VALUE: {
                      block: {
                        type: 'ck_ultrasonic_cm',
                        fields: { TRIG: p.defaultTrigPin, ECHO: p.defaultEchoPin },
                      },
                    },
                  },
                  next: {
                    block: {
                      type: 'ck_serial_print',
                      fields: { MODE: 'println' },
                      inputs: {
                        TEXT: {
                          block: {
                            type: 'ck_text_join',
                            inputs: {
                              A: txt('距离(cm): '),
                              B: { block: { type: 'variables_get', fields: { VAR: { id: 'var_dist' } } } },
                            },
                          },
                        },
                      },
                      next: {
                        block: {
                          type: 'controls_if',
                          inputs: {
                            IF0: {
                              block: {
                                type: 'logic_operation',
                                fields: { OP: 'AND' },
                                inputs: {
                                  A: {
                                    block: {
                                      type: 'logic_compare',
                                      fields: { OP: 'GT' },
                                      inputs: {
                                        A: { block: { type: 'variables_get', fields: { VAR: { id: 'var_dist' } } } },
                                        B: num(0),
                                      },
                                    },
                                  },
                                  B: {
                                    block: {
                                      type: 'logic_compare',
                                      fields: { OP: 'LT' },
                                      inputs: {
                                        A: { block: { type: 'variables_get', fields: { VAR: { id: 'var_dist' } } } },
                                        B: num(20),
                                      },
                                    },
                                  },
                                },
                              },
                            },
                            DO0: {
                              block: {
                                type: 'ck_tone',
                                fields: { PIN: buzzPin },
                                inputs: { FREQ: num(880), DUR: num(150) },
                              },
                            },
                          },
                          next: {
                            block: {
                              type: 'ck_delay',
                              fields: { UNIT: 'ms' },
                              inputs: { TIME: num(300) },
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
        [{ name: '距离', id: 'var_dist' }],
      );
    },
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
                next: {
                  block: {
                    type: 'ck_oled_init',
                    fields: { ADDR: '0x3C' },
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
                type: 'ck_every_ms',
                inputs: {
                  MS: num(2000),
                  DO: {
                    block: {
                      type: 'variables_set',
                      fields: { VAR: { id: 'var_temp' } },
                      inputs: {
                        VALUE: {
                          block: { type: 'ck_dht_read', fields: { MODEL: 'DHT22', PIN: '4', METRIC: 'temp' } },
                        },
                      },
                      next: {
                        block: {
                          type: 'variables_set',
                          fields: { VAR: { id: 'var_hum' } },
                          inputs: {
                            VALUE: {
                              block: { type: 'ck_dht_read', fields: { MODEL: 'DHT22', PIN: '4', METRIC: 'hum' } },
                            },
                          },
                          next: {
                            block: {
                              type: 'ck_oled_clear',
                              next: {
                                block: {
                                  type: 'ck_oled_text',
                                  fields: { SIZE: '2' },
                                  inputs: {
                                    X: num(0),
                                    Y: num(6),
                                    TEXT: {
                                      block: {
                                        type: 'ck_text_join',
                                        inputs: {
                                          A: txt('T: '),
                                          B: { block: { type: 'variables_get', fields: { VAR: { id: 'var_temp' } } } },
                                        },
                                      },
                                    },
                                  },
                                  next: {
                                    block: {
                                      type: 'ck_oled_text',
                                      fields: { SIZE: '2' },
                                      inputs: {
                                        X: num(0),
                                        Y: num(34),
                                        TEXT: {
                                          block: {
                                            type: 'ck_text_join',
                                            inputs: {
                                              A: txt('H: '),
                                              B: { block: { type: 'variables_get', fields: { VAR: { id: 'var_hum' } } } },
                                            },
                                          },
                                        },
                                      },
                                      next: {
                                        block: { type: 'ck_oled_show' },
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
        },
      ],
      [
        { name: '温度', id: 'var_temp' },
        { name: '湿度', id: 'var_hum' },
      ],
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
              next: {
                block: {
                  type: 'ck_wifi_ap',
                  inputs: { SSID: txt('CK-LED-Control'), PASS: txt('12345678') },
                },
              },
            },
          },
        },
      },
      {
        type: 'ck_webserver_route',
        x: 28,
        y: 196,
        fields: { ROUTE: '/' },
        inputs: {
          RESP: txt('<h2>ESP32 控制面板</h2><p><a href="/on">开灯</a> | <a href="/off">关灯</a></p>'),
        },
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
];
