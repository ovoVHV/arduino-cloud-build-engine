// Mixly-grade comprehensive peripheral, communication, sensor, actuator, display, storage & ESP32 IoT blocks.
// Every third-party block maps 1:1 to a preinstalled & precompiled library on CK Arduino Studio's server.

export const PERIPH_COLORS = {
  comm: '#0284c7',
  sensor: '#ea580c',
  actuator: '#dc2626',
  display: '#9333ea',
  storage: '#475569',
  esp32: '#db2777',
};
import { sensors } from './blocks-modules.mjs?v=1';

const compactScreen = () => globalThis.matchMedia?.('(max-width: 520px)').matches;

const COLOUR_PRESETS = [
  ['● 红色', '255, 0, 0'],
  ['● 橙色', '255, 96, 0'],
  ['● 黄色', '255, 210, 0'],
  ['● 绿色', '0, 220, 60'],
  ['● 青色', '0, 220, 255'],
  ['● 蓝色', '0, 90, 255'],
  ['● 紫色', '170, 0, 255'],
  ['● 粉色', '255, 40, 150'],
  ['○ 白色', '255, 255, 255'],
  ['× 熄灭', '0, 0, 0'],
];

const NOTES = [
  ['低音 Do (C4 · 262Hz)', '262'],
  ['低音 Re (D4 · 294Hz)', '294'],
  ['低音 Mi (E4 · 330Hz)', '330'],
  ['低音 Fa (F4 · 349Hz)', '349'],
  ['低音 Sol (G4 · 392Hz)', '392'],
  ['低音 La (A4 · 440Hz)', '440'],
  ['低音 Si (B4 · 494Hz)', '494'],
  ['中音 Do (C5 · 523Hz)', '523'],
  ['中音 Re (D5 · 587Hz)', '587'],
  ['中音 Mi (E5 · 659Hz)', '659'],
  ['中音 Fa (F5 · 698Hz)', '698'],
  ['中音 Sol (G5 · 784Hz)', '784'],
  ['中音 La (A5 · 880Hz)', '880'],
  ['中音 Si (B5 · 988Hz)', '988'],
  ['高音 Do (C6 · 1047Hz)', '1047'],
];

const MATRIX_PATTERNS = [
  ['笑脸', 'smile'],
  ['爱心', 'heart'],
  ['向上箭头', 'up'],
  ['对勾 ✓', 'check'],
  ['叉号 ×', 'cross'],
  ['全灭清空', 'clear'],
];

export function registerPeripheralBlocks(Blockly, { pinDropdown }) {
  const def = (type, initFn) => {
    Blockly.Blocks[type] = { init: initFn };
  };

  // ==================== 通信 (Serial / UART2 / I2C / IR / JSON) ====================
  def('ck_serial_begin', function () {
    this.appendDummyInput()
      .appendField('初始化串口 波特率')
      .appendField(new Blockly.FieldDropdown([['115200 (推荐)', '115200'], ['9600', '9600'], ['57600', '57600'], ['460800', '460800']]), 'BAUD');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.comm);
    this.setTooltip('开启默认硬件串口通信');
  });

  def('ck_serial_print', function () {
    this.appendValueInput('TEXT').appendField('串口打印');
    this.appendDummyInput().appendField(new Blockly.FieldDropdown([['并换行', 'println'], ['不换行', 'print']]), 'MODE');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.comm);
    this.setTooltip('向串口监视器打印文字或数值（自动补 Serial.begin）');
  });

  def('ck_serial_write', function () {
    this.appendValueInput('BYTE').setCheck('Number').appendField('串口发送原始字节');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.comm);
    this.setTooltip('通过 Serial.write() 发送单个原始字节 (0~255)');
  });

  def('ck_serial_available', function () {
    this.appendDummyInput().appendField('串口有可读数据');
    this.setOutput(true, 'Boolean'); this.setColour(PERIPH_COLORS.comm);
  });

  def('ck_serial_read_string', function () {
    this.appendDummyInput().appendField('读取串口一行文本');
    this.setOutput(true, 'String'); this.setColour(PERIPH_COLORS.comm);
  });

  def('ck_serial_read_byte', function () {
    this.appendDummyInput().appendField('读取串口单字节/字符');
    this.setOutput(true, 'Number'); this.setColour(PERIPH_COLORS.comm);
  });

  def('ck_serial_parse', function () {
    this.appendDummyInput()
      .appendField('读取串口中的')
      .appendField(new Blockly.FieldDropdown([['整数 parseInt()', 'int'], ['小数 parseFloat()', 'float']]), 'KIND');
    this.setOutput(true, 'Number'); this.setColour(PERIPH_COLORS.comm);
  });

  // SoftSerial / Secondary UART (AVR SoftwareSerial, ESP32 HardwareSerial(2))
  def('ck_uart2_init', function () {
    this.appendDummyInput()
      .appendField('初始化辅助串口/软串口 RX')
      .appendField(pinDropdown('input'), 'RX')
      .appendField('TX')
      .appendField(pinDropdown('output'), 'TX')
      .appendField('波特率')
      .appendField(new Blockly.FieldDropdown([['9600', '9600'], ['115200', '115200'], ['38400', '38400']]), 'BAUD');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.comm);
    this.setTooltip('连接蓝牙 HC-05/06、GPS、语音模块等（AVR 自动用 SoftwareSerial，ESP32 自动用 HardwareSerial）');
  });

  def('ck_uart2_print', function () {
    this.appendValueInput('TEXT').appendField('辅助串口发送');
    this.appendDummyInput().appendField(new Blockly.FieldDropdown([['并换行', 'println'], ['不换行', 'print']]), 'MODE');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.comm);
  });

  def('ck_uart2_available', function () {
    this.appendDummyInput().appendField('辅助串口有可读数据');
    this.setOutput(true, 'Boolean'); this.setColour(PERIPH_COLORS.comm);
  });

  def('ck_uart2_read_string', function () {
    this.appendDummyInput().appendField('读取辅助串口一行文本');
    this.setOutput(true, 'String'); this.setColour(PERIPH_COLORS.comm);
  });

  // I2C Wire
  def('ck_i2c_begin', function () {
    this.appendDummyInput().appendField('初始化 I2C 总线 (Wire.begin)');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.comm);
  });

  def('ck_i2c_write_reg', function () {
    this.appendValueInput('ADDR').setCheck('Number').appendField('I2C 向地址');
    this.appendValueInput('REG').setCheck('Number').appendField('寄存器');
    this.appendValueInput('VAL').setCheck('Number').appendField('写入字节');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.comm);
  });

  def('ck_i2c_read_reg', function () {
    this.appendValueInput('ADDR').setCheck('Number').appendField('I2C 从地址');
    this.appendValueInput('REG').setCheck('Number').appendField('寄存器读取 1 字节');
    this.setInputsInline(true); this.setOutput(true, 'Number');
    this.setColour(PERIPH_COLORS.comm);
  });

  // IRremote v4
  def('ck_ir_recv_init', function () {
    this.appendDummyInput()
      .appendField('初始化红外接收 引脚')
      .appendField(pinDropdown('input'), 'PIN');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.comm);
    this.setTooltip('初始化红外遥控接收头（使用 IRremote 库）');
  });

  def('ck_ir_recv_available', function () {
    this.appendDummyInput().appendField('收到红外遥控信号');
    this.setOutput(true, 'Boolean'); this.setColour(PERIPH_COLORS.comm);
  });

  def('ck_ir_recv_code', function () {
    this.appendDummyInput()
      .appendField('获取红外')
      .appendField(new Blockly.FieldDropdown([['按键命令码 (command)', 'cmd'], ['原始编码 (raw)', 'raw']]), 'KIND');
    this.setOutput(true, 'Number'); this.setColour(PERIPH_COLORS.comm);
  });

  def('ck_ir_recv_resume', function () {
    this.appendDummyInput().appendField('红外接收继续监听下一次按键');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.comm);
  });

  def('ck_ir_send_nec', function () {
    this.appendDummyInput()
      .appendField('红外发射(NEC) 引脚')
      .appendField(pinDropdown('output'), 'PIN');
    this.appendValueInput('ADDR').setCheck('Number').appendField('地址');
    this.appendValueInput('CMD').setCheck('Number').appendField('命令码');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.comm);
  });

  // ArduinoJson v7
  def('ck_json_make', function () {
    this.appendValueInput('K1').appendField('打包 JSON  键1');
    this.appendValueInput('V1').appendField('值1');
    this.appendValueInput('K2').appendField('键2');
    this.appendValueInput('V2').appendField('值2');
    this.setInputsInline(true); this.setOutput(true, 'String');
    this.setColour(PERIPH_COLORS.comm);
    this.setTooltip('使用 ArduinoJson 生成标准 JSON 文本（键2留空则只输出 1 个字段）');
  });

  def('ck_json_get', function () {
    this.appendValueInput('JSON').appendField('解析 JSON');
    this.appendValueInput('KEY').appendField('提取字段');
    this.appendDummyInput().appendField(new Blockly.FieldDropdown([['作为文本', 'str'], ['作为数值', 'num']]), 'KIND');
    this.setInputsInline(true); this.setOutput(true, null);
    this.setColour(PERIPH_COLORS.comm);
    this.setTooltip('从 JSON 字符串中安全提取指定键的文本或数字值');
  });

  // ==================== 传感器 (Sensors) ====================
  def('ck_button_pressed', function () {
    this.appendDummyInput()
      .appendField('按键模块 引脚')
      .appendField(pinDropdown(() => this.getFieldValue('TRIG') === 'high' ? 'input' : 'pullup'), 'PIN')
      .appendField(new Blockly.FieldDropdown([['被按下 (低电平/内部上拉)', 'low'], ['被触发 (高电平/人体PIR)', 'high']]), 'TRIG');
    this.setOutput(true, 'Boolean'); this.setColour(PERIPH_COLORS.sensor);
    this.setTooltip('检测轻触按键、红外避障、触摸或人体热释电 PIR 传感器是否触发');
  });

  def('ck_analog_percent', function () {
    this.appendDummyInput()
      .appendField('读取模拟传感器百分比(0~100%) 引脚')
      .appendField(pinDropdown('analog'), 'PIN');
    this.setOutput(true, 'Number'); this.setColour(PERIPH_COLORS.sensor);
    this.setTooltip('适用于电位器、光敏、土壤湿度、雨滴、声音、烟雾等模拟模块，自动按 AVR(1023)/ESP32(4095) 换算');
  });

  def('ck_ultrasonic_cm', function () {
    this.appendDummyInput()
      .appendField('HC-SR04 超声波测距(cm) Trig')
      .appendField(pinDropdown('output'), 'TRIG')
      .appendField('Echo')
      .appendField(pinDropdown('input'), 'ECHO');
    this.setOutput(true, 'Number'); this.setColour(PERIPH_COLORS.sensor);
  });

  def('ck_dht_read', function () {
    this.appendDummyInput()
      .appendField('读取')
      .appendField(new Blockly.FieldDropdown([['DHT11', 'DHT11'], ['DHT22', 'DHT22']]), 'MODEL')
      .appendField('引脚')
      .appendField(pinDropdown('output'), 'PIN')
      .appendField('的')
      .appendField(new Blockly.FieldDropdown([['温度 (°C)', 'temp'], ['湿度 (%)', 'hum']]), 'METRIC');
    this.setOutput(true, 'Number'); this.setColour(PERIPH_COLORS.sensor);
  });

  def('ck_ds18b20_read', function () {
    this.appendDummyInput()
      .appendField('读取 DS18B20 防水温度(°C) 引脚')
      .appendField(pinDropdown('output'), 'PIN');
    this.setOutput(true, 'Number'); this.setColour(PERIPH_COLORS.sensor);
  });

  def('ck_bme280_read', function () {
    this.appendDummyInput()
      .appendField('读取 BME280 (I2C)')
      .appendField(new Blockly.FieldDropdown([
        ['温度 (°C)', 'temp'], ['湿度 (%)', 'hum'], ['气压 (hPa)', 'press'], ['估算海拔 (m)', 'alt'],
      ]), 'METRIC');
    this.setOutput(true, 'Number'); this.setColour(PERIPH_COLORS.sensor);
    this.setTooltip('读取 BME280 环境温湿度气压传感器（自动兼容 0x76 / 0x77 地址）');
  });

  def('ck_aht20_read', function () {
    this.appendDummyInput()
      .appendField('读取 AHT10/AHT20 (I2C)')
      .appendField(new Blockly.FieldDropdown([['温度 (°C)', 'temp'], ['湿度 (%)', 'hum']]), 'METRIC');
    this.setOutput(true, 'Number'); this.setColour(PERIPH_COLORS.sensor);
  });

  def('ck_bh1750_read', function () {
    this.appendDummyInput().appendField('读取 BH1750 光照强度 (Lux)');
    this.setOutput(true, 'Number'); this.setColour(PERIPH_COLORS.sensor);
  });

  def('ck_mlx90614_read', function () {
    this.appendDummyInput()
      .appendField('读取 MLX90614 红外非接触测温')
      .appendField(new Blockly.FieldDropdown([['目标物体温度 (°C)', 'obj'], ['环境温度 (°C)', 'amb']]), 'KIND');
    this.setOutput(true, 'Number'); this.setColour(PERIPH_COLORS.sensor);
  });

  def('ck_mpu6050_read', function () {
    this.appendDummyInput()
      .appendField('读取 MPU6050 六轴姿态')
      .appendField(new Blockly.FieldDropdown([
        ['X 轴倾角 (°)', 'ax'], ['Y 轴倾角 (°)', 'ay'], ['Z 轴航向角 (°)', 'az'],
        ['X 加速度 (g)', 'accx'], ['Y 加速度 (g)', 'accy'], ['Z 加速度 (g)', 'accz'],
      ]), 'AXIS');
    this.setOutput(true, 'Number'); this.setColour(PERIPH_COLORS.sensor);
  });

  def('ck_vl53l0x_read', function () {
    this.appendDummyInput().appendField('读取 VL53L0X 激光测距 (mm)');
    this.setOutput(true, 'Number'); this.setColour(PERIPH_COLORS.sensor);
  });

  def('ck_hx711_init', function () {
    this.appendDummyInput()
      .appendField('初始化 HX711 电子秤 DOUT')
      .appendField(pinDropdown('input'), 'DOUT')
      .appendField('SCK')
      .appendField(pinDropdown('output'), 'SCK');
    this.appendValueInput('SCALE').setCheck('Number').appendField('校准系数');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.sensor);
  });

  def('ck_hx711_read', function () {
    this.appendDummyInput().appendField('读取 HX711 当前重量 (g)');
    this.setOutput(true, 'Number'); this.setColour(PERIPH_COLORS.sensor);
  });

  def('ck_rfid_init', function () {
    this.appendDummyInput()
      .appendField('初始化 MFRC522 RFID (SPI) SS/SDA')
      .appendField(pinDropdown('output'), 'SS')
      .appendField('RST')
      .appendField(pinDropdown('output'), 'RST');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.sensor);
  });

  def('ck_rfid_read_uid', function () {
    this.appendDummyInput().appendField('读取 MFRC522 刷卡卡号 UID (无卡为空)');
    this.setOutput(true, 'String'); this.setColour(PERIPH_COLORS.sensor);
  });

  def('ck_rtc_get', function () {
    this.appendDummyInput()
      .appendField('读取 DS3231 实时时钟')
      .appendField(new Blockly.FieldDropdown([
        ['年', 'year'], ['月', 'month'], ['日', 'day'], ['时', 'hour'], ['分', 'minute'], ['秒', 'second'],
      ]), 'PART');
    this.setOutput(true, 'Number'); this.setColour(PERIPH_COLORS.sensor);
  });

  def('ck_tcs34725_read', function () {
    this.appendDummyInput()
      .appendField('读取 TCS34725 颜色通道')
      .appendField(new Blockly.FieldDropdown([['红 R', 'r'], ['绿 G', 'g'], ['蓝 B', 'b'], ['亮度 C', 'c']]), 'CH');
    this.setOutput(true, 'Number'); this.setColour(PERIPH_COLORS.sensor);
  });

  // ==================== 执行器与电机 (Actuators & Motors) ====================
  def('ck_servo_write', function () {
    this.appendDummyInput()
      .appendField('舵机 引脚')
      .appendField(pinDropdown('pwm'), 'PIN')
      .appendField('转到角度');
    this.appendValueInput('ANGLE').setCheck('Number');
    this.appendDummyInput().appendField('° (0~180)');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.actuator);
  });

  def('ck_servo_detach', function () {
    this.appendDummyInput()
      .appendField('释放舵机力矩 引脚')
      .appendField(pinDropdown('pwm'), 'PIN');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.actuator);
  });

  def('ck_pca9685_servo', function () {
    this.appendValueInput('CH').setCheck('Number').appendField('PCA9685 16路舵机板 通道(0~15)');
    this.appendValueInput('ANGLE').setCheck('Number').appendField('转到角度(0~180)');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.actuator);
  });

  def('ck_dc_motor', function () {
    this.appendDummyInput()
      .appendField('直流电机 (L298N) 引脚 A')
      .appendField(pinDropdown('pwm'), 'IN1')
      .appendField('引脚 B')
      .appendField(pinDropdown('pwm'), 'IN2');
    this.appendValueInput('SPEED').setCheck('Number').appendField('速度(-255~255)');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.actuator);
    this.setTooltip('正数正转、负数反转、0 停止，直接适配 L298N / DRV8833 / L9110S 电机驱动模块');
  });

  def('ck_car_move', function () {
    this.appendDummyInput()
      .appendField('双轮小车 动作')
      .appendField(new Blockly.FieldDropdown([
        ['前进', 'fwd'], ['后退', 'back'], ['原地左转', 'left'], ['原地右转', 'right'], ['停止', 'stop'],
      ]), 'DIR')
      .appendField('左轮')
      .appendField(pinDropdown('pwm'), 'L1')
      .appendField('/')
      .appendField(pinDropdown('pwm'), 'L2')
      .appendField('右轮')
      .appendField(pinDropdown('pwm'), 'R1')
      .appendField('/')
      .appendField(pinDropdown('pwm'), 'R2');
    this.appendValueInput('SPEED').setCheck('Number').appendField('速度(0~255)');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.actuator);
  });

  def('ck_stepper_init', function () {
    this.appendValueInput('STEPS').setCheck('Number').appendField('初始化 4线步进电机 每圈步数');
    this.appendDummyInput()
      .appendField('IN1').appendField(pinDropdown('output'), 'P1')
      .appendField('IN2').appendField(pinDropdown('output'), 'P2')
      .appendField('IN3').appendField(pinDropdown('output'), 'P3')
      .appendField('IN4').appendField(pinDropdown('output'), 'P4');
    this.appendValueInput('RPM').setCheck('Number').appendField('转速(RPM)');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.actuator);
  });

  def('ck_stepper_step', function () {
    this.appendValueInput('STEPS').setCheck('Number').appendField('步进电机 转动步数(正/负)');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.actuator);
  });

  def('ck_relay_set', function () {
    this.appendDummyInput()
      .appendField('继电器 引脚')
      .appendField(pinDropdown('output'), 'PIN')
      .appendField(new Blockly.FieldDropdown([['吸合 (开)', 'on'], ['断开 (关)', 'off']]), 'STATE')
      .appendField(new Blockly.FieldDropdown([['高电平触发', 'high'], ['低电平触发', 'low']]), 'ACTIVE');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.actuator);
  });

  def('ck_buzzer_note', function () {
    this.appendDummyInput()
      .appendField('蜂鸣器演奏 引脚')
      .appendField(pinDropdown('output'), 'PIN')
      .appendField('音符')
      .appendField(new Blockly.FieldDropdown(NOTES), 'FREQ')
      .appendField('节拍')
      .appendField(new Blockly.FieldDropdown([['半拍 (250ms)', '250'], ['1 拍 (500ms)', '500'], ['2 拍 (1000ms)', '1000'], ['四分之一拍 (125ms)', '125']]), 'MS');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.actuator);
  });

  def('ck_dfplayer_init', function () {
    this.appendDummyInput()
      .appendField('初始化 DFPlayer MP3 串口 RX')
      .appendField(pinDropdown('input'), 'RX')
      .appendField('TX')
      .appendField(pinDropdown('output'), 'TX');
    this.appendValueInput('VOL').setCheck('Number').appendField('音量(0~30)');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.actuator);
  });

  def('ck_dfplayer_cmd', function () {
    this.appendDummyInput()
      .appendField('DFPlayer MP3')
      .appendField(new Blockly.FieldDropdown([
        ['播放第 N 首', 'play'], ['设置音量 (0~30)', 'volume'], ['暂停播放', 'pause'], ['继续播放', 'start'], ['下一首', 'next'],
      ]), 'CMD');
    this.appendValueInput('ARG').setCheck('Number').appendField('参数');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.actuator);
  });

  // ==================== 显示与灯效 (Display & LED) ====================
  def('ck_neopixel_init', function () {
    this.appendDummyInput()
      .appendField('初始化 WS2812 彩灯 引脚')
      .appendField(pinDropdown('output'), 'PIN');
    this.appendValueInput('COUNT').setCheck('Number').appendField('灯珠数');
    this.appendValueInput('BRIGHT').setCheck('Number').appendField('亮度(0~255)');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.display);
  });

  def('ck_neopixel_set_preset', function () {
    this.appendValueInput('IDX').setCheck('Number').appendField('WS2812 第');
    this.appendDummyInput()
      .appendField('颗灯设为')
      .appendField(new Blockly.FieldDropdown(COLOUR_PRESETS), 'COLOR')
      .appendField('并刷新');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.display);
  });

  def('ck_neopixel_set_rgb', function () {
    this.appendValueInput('IDX').setCheck('Number').appendField('WS2812 第');
    this.appendValueInput('R').setCheck('Number').appendField('颗灯 R');
    this.appendValueInput('G').setCheck('Number').appendField('G');
    this.appendValueInput('B').setCheck('Number').appendField('B');
    this.appendDummyInput().appendField('并刷新');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.display);
  });

  def('ck_neopixel_hsv', function () {
    this.appendValueInput('IDX').setCheck('Number').appendField('WS2812 第');
    this.appendValueInput('HUE').setCheck('Number').appendField('颗灯 彩虹色相(0~65535)');
    this.appendDummyInput().appendField('并刷新');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.display);
  });

  def('ck_neopixel_fill', function () {
    this.appendDummyInput()
      .appendField('WS2812 全部灯珠设为')
      .appendField(new Blockly.FieldDropdown(COLOUR_PRESETS), 'COLOR');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.display);
  });

  def('ck_oled_init', function () {
    const line = this.appendDummyInput()
      .appendField('初始化 OLED 128×64')
      .appendField(new Blockly.FieldDropdown([['SSD1306', 'SSD1306'], ['SH1106', 'SH1106']]), 'DRIVER');
    (compactScreen() ? this.appendDummyInput() : line)
      .appendField('(I2C')
      .appendField(new Blockly.FieldDropdown([['0x3C (常用)', '0x3C'], ['0x3D', '0x3D']]), 'ADDR')
      .appendField(')');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.display);
  });

  def('ck_oled_clear', function () {
    this.appendDummyInput().appendField('OLED 清屏缓存');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.display);
  });

  def('ck_oled_text', function () {
    this.appendValueInput('X').setCheck('Number').appendField('OLED 在 X');
    this.appendValueInput('Y').setCheck('Number').appendField('Y');
    this.appendDummyInput().appendField('字号').appendField(new Blockly.FieldDropdown([['1 (小)', '1'], ['2 (中)', '2'], ['3 (大)', '3']]), 'SIZE').appendField('显示');
    this.appendValueInput('TEXT');
    this.setInputsInline(!compactScreen()); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.display);
  });

  def('ck_oled_shape', function () {
    this.appendDummyInput()
      .appendField('OLED 绘制')
      .appendField(new Blockly.FieldDropdown([
        ['直线 (x1,y1→x2,y2)', 'line'], ['空心矩形 (x,y,宽,高)', 'rect'],
        ['实心矩形 (x,y,宽,高)', 'fillRect'], ['空心圆 (x,y,半径)', 'circle'], ['实心圆 (x,y,半径)', 'fillCircle'],
      ]), 'SHAPE');
    this.appendValueInput('A').setCheck('Number').appendField('参数1');
    this.appendValueInput('B').setCheck('Number').appendField('参数2');
    this.appendValueInput('C').setCheck('Number').appendField('参数3');
    this.appendValueInput('D').setCheck('Number').appendField('参数4');
    this.setInputsInline(!compactScreen()); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.display);
  });

  def('ck_oled_show', function () {
    this.appendDummyInput().appendField('OLED 刷新显示画面');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.display);
  });

  def('ck_lcd1602_init', function () {
    this.appendDummyInput()
      .appendField('初始化 LCD1602 I2C 液晶屏 地址')
      .appendField(new Blockly.FieldDropdown([['0x27 (常用)', '0x27'], ['0x3F', '0x3F']]), 'ADDR');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.display);
  });

  def('ck_lcd1602_print', function () {
    this.appendValueInput('COL').setCheck('Number').appendField('LCD1602 第');
    this.appendValueInput('ROW').setCheck('Number').appendField('列  第');
    this.appendValueInput('TEXT').appendField('行 显示');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.display);
  });

  def('ck_lcd1602_clear', function () {
    this.appendDummyInput().appendField('LCD1602 清屏');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.display);
  });

  def('ck_tm1637_init', function () {
    this.appendDummyInput()
      .appendField('初始化 TM1637 四位数码管 CLK')
      .appendField(pinDropdown('output'), 'CLK')
      .appendField('DIO')
      .appendField(pinDropdown('output'), 'DIO');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.display);
  });

  def('ck_tm1637_show', function () {
    this.appendValueInput('NUM').setCheck('Number').appendField('TM1637 数码管显示整数');
    this.appendDummyInput().appendField(new Blockly.FieldDropdown([['无冒号', '0'], ['带时钟冒号 (:)', '0x40']]), 'DOTS');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.display);
  });

  def('ck_tm1637_clear', function () {
    this.appendDummyInput().appendField('TM1637 数码管清屏');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.display);
  });

  def('ck_max7219_init', function () {
    this.appendDummyInput()
      .appendField('初始化 MAX7219 8×8 点阵 DIN')
      .appendField(pinDropdown('output'), 'DIN')
      .appendField('CLK')
      .appendField(pinDropdown('output'), 'CLK')
      .appendField('CS')
      .appendField(pinDropdown('output'), 'CS');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.display);
  });

  def('ck_max7219_led', function () {
    this.appendValueInput('ROW').setCheck('Number').appendField('MAX7219 第');
    this.appendValueInput('COL').setCheck('Number').appendField('行 第');
    this.appendDummyInput().appendField('列').appendField(new Blockly.FieldDropdown([['点亮', 'true'], ['熄灭', 'false']]), 'ON');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.display);
  });

  def('ck_max7219_preset', function () {
    this.appendDummyInput()
      .appendField('MAX7219 8×8 点阵显示内置图案')
      .appendField(new Blockly.FieldDropdown(MATRIX_PATTERNS), 'PAT');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.display);
  });

  // ==================== 存储 (EEPROM on AVR / Preferences NVS on ESP32) ====================
  def('ck_storage_write_int', function () {
    this.appendValueInput('SLOT').setCheck('Number').appendField('掉电保存整数 槽位(0~31)');
    this.appendValueInput('VAL').setCheck('Number').appendField('数值');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.storage);
    this.setTooltip('断电不丢失存储（AVR 自动使用 EEPROM，ESP32 自动使用 Preferences NVS 闪存）');
  });

  def('ck_storage_read_int', function () {
    this.appendValueInput('SLOT').setCheck('Number').appendField('读取掉电整数 槽位(0~31)');
    this.setInputsInline(true); this.setOutput(true, 'Number');
    this.setColour(PERIPH_COLORS.storage);
  });

  // ==================== ESP32 物联网与系统 ====================
  def('ck_wifi_connect', function () {
    this.appendValueInput('SSID').appendField('连接 WiFi 名称');
    this.appendValueInput('PASS').appendField('密码');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.esp32);
  });

  def('ck_wifi_ap', function () {
    this.appendValueInput('SSID').appendField('开启 WiFi 热点 名称');
    this.appendValueInput('PASS').appendField('密码(≥8位)');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.esp32);
  });

  def('ck_wifi_connected', function () {
    this.appendDummyInput().appendField('WiFi 已连接');
    this.setOutput(true, 'Boolean'); this.setColour(PERIPH_COLORS.esp32);
  });

  def('ck_wifi_ip', function () {
    this.appendDummyInput().appendField('本机 WiFi IP 地址');
    this.setOutput(true, 'String'); this.setColour(PERIPH_COLORS.esp32);
  });

  def('ck_wifi_rssi', function () {
    this.appendDummyInput().appendField('当前 WiFi 信号强度 (dBm)');
    this.setOutput(true, 'Number'); this.setColour(PERIPH_COLORS.esp32);
  });

  def('ck_ntp_sync', function () {
    this.appendDummyInput().appendField('NTP 同步北京时间 (UTC+8)');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.esp32);
  });

  def('ck_ntp_get', function () {
    this.appendDummyInput()
      .appendField('获取网络时间')
      .appendField(new Blockly.FieldDropdown([
        ['完整时间 (HH:MM:SS)', 'hms'], ['日期 (YYYY-MM-DD)', 'ymd'],
        ['小时 (0~23)', 'hour'], ['分钟 (0~59)', 'min'], ['秒 (0~59)', 'sec'],
      ]), 'PART');
    this.setOutput(true, null); this.setColour(PERIPH_COLORS.esp32);
  });

  def('ck_http_get', function () {
    this.appendValueInput('URL').appendField('HTTP GET 请求网址');
    this.setInputsInline(true); this.setOutput(true, 'String');
    this.setColour(PERIPH_COLORS.esp32);
    this.setTooltip('向指定 HTTP/HTTPS 接口发起 GET 请求并返回响应正文');
  });

  def('ck_http_post', function () {
    this.appendValueInput('URL').appendField('HTTP POST 网址');
    this.appendValueInput('BODY').appendField('发送 JSON 内容');
    this.setInputsInline(true); this.setOutput(true, 'String');
    this.setColour(PERIPH_COLORS.esp32);
  });

  def('ck_mqtt_connect', function () {
    this.appendValueInput('HOST').appendField('连接 MQTT 服务器');
    this.appendValueInput('PORT').setCheck('Number').appendField('端口');
    this.appendValueInput('CID').appendField('设备 ID');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.esp32);
    this.setTooltip('连接 MQTT 物联网代理（如 broker.emqx.io 1883），自动在 loop 中维持心跳');
  });

  def('ck_mqtt_publish', function () {
    this.appendValueInput('TOPIC').appendField('MQTT 发布到主题');
    this.appendValueInput('MSG').appendField('消息');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.esp32);
  });

  def('ck_mqtt_on_msg', function () {
    this.appendDummyInput()
      .appendField('📡 当收到 MQTT 主题')
      .appendField(new Blockly.FieldTextInput('ck/cmd'), 'TOPIC')
      .appendField('的消息时');
    this.appendStatementInput('DO');
    this.setColour(PERIPH_COLORS.esp32);
    this.setTooltip('订阅指定 MQTT 主题，收到消息时触发内部积木（用「收到的 MQTT 消息文本」块读取内容）');
  });

  def('ck_mqtt_payload', function () {
    this.appendDummyInput().appendField('收到的 MQTT 消息文本');
    this.setOutput(true, 'String'); this.setColour(PERIPH_COLORS.esp32);
  });

  def('ck_webserver_route', function () {
    this.appendDummyInput()
      .appendField('🌐 当网页访问路径')
      .appendField(new Blockly.FieldTextInput('/'), 'ROUTE');
    this.appendStatementInput('DO').appendField('执行');
    this.appendValueInput('RESP').appendField('并返回网页内容');
    this.setColour(PERIPH_COLORS.esp32);
  });

  def('ck_webserver_arg', function () {
    this.appendValueInput('KEY').appendField('获取网页参数名');
    this.setInputsInline(true); this.setOutput(true, 'String');
    this.setColour(PERIPH_COLORS.esp32);
  });

  def('ck_esp_free_heap', function () {
    this.appendDummyInput().appendField('ESP32 剩余内存 (KB)');
    this.setOutput(true, 'Number'); this.setColour(PERIPH_COLORS.esp32);
  });

  def('ck_esp_chip_temp', function () {
    this.appendDummyInput().appendField('ESP32 芯片内部温度 (°C)');
    this.setOutput(true, 'Number'); this.setColour(PERIPH_COLORS.esp32);
  });

  def('ck_esp_deep_sleep', function () {
    this.appendValueInput('SEC').setCheck('Number').appendField('ESP32 深度休眠');
    this.appendDummyInput().appendField('秒后自动重启');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.esp32);
  });

  def('ck_esp_restart', function () {
    this.appendDummyInput().appendField('ESP32 立即软件重启');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.esp32);
  });

  // --- ESP-NOW 无路由器点对点/广播无线通信 ---
  def('ck_espnow_init', function () {
    this.appendDummyInput()
      .appendField('初始化 ESP-NOW 无线通信  信道')
      .appendField(new Blockly.FieldDropdown([
        ['1 (默认)', '1'], ['2', '2'], ['3', '3'], ['4', '4'], ['5', '5'],
        ['6', '6'], ['7', '7'], ['8', '8'], ['9', '9'], ['10', '10'], ['11', '11'], ['12', '12'], ['13', '13'],
      ]), 'CH');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.esp32);
    this.setTooltip('开启 ESP-NOW 免路由器高速无线通信（收发双方需设为相同信道，建议 Core 3.x）');
  });

  def('ck_espnow_mac', function () {
    this.appendDummyInput().appendField('获取本机 WiFi MAC 地址');
    this.setOutput(true, 'String'); this.setColour(PERIPH_COLORS.esp32);
    this.setTooltip('返回形如 AA:BB:CC:DD:EE:FF 的本机 MAC 地址，用于 ESP-NOW 点对点配对');
  });

  def('ck_espnow_add_peer', function () {
    this.appendValueInput('MAC').appendField('ESP-NOW 添加目标设备 MAC');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.esp32);
    this.setTooltip('添加目标 ESP32 的 MAC 地址（填 FF:FF:FF:FF:FF:FF 为全场广播）');
  });

  def('ck_espnow_send', function () {
    this.appendValueInput('MAC').appendField('ESP-NOW 向 MAC');
    this.appendValueInput('MSG').appendField('发送文本');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(PERIPH_COLORS.esp32);
    this.setTooltip('向指定 MAC 或广播地址 FF:FF:FF:FF:FF:FF 发送无线文本消息（自动配对，最长 240 字节）');
  });

  def('ck_espnow_send_ok', function () {
    this.appendDummyInput().appendField('上次 ESP-NOW 发送成功');
    this.setOutput(true, 'Boolean'); this.setColour(PERIPH_COLORS.esp32);
  });

  def('ck_espnow_on_recv', function () {
    this.appendDummyInput().appendField('📡 当收到 ESP-NOW 无线消息时');
    this.appendStatementInput('DO').appendField('执行');
    this.setColour(PERIPH_COLORS.esp32);
    this.setTooltip('收到其他 ESP32 发来的 ESP-NOW 消息时触发（安全在 loop 中执行，内部可放心放 OLED / 舵机 / 延时）');
  });

  def('ck_espnow_msg', function () {
    this.appendDummyInput().appendField('收到的 ESP-NOW 消息文本');
    this.setOutput(true, 'String'); this.setColour(PERIPH_COLORS.esp32);
  });

  def('ck_espnow_sender_mac', function () {
    this.appendDummyInput().appendField('ESP-NOW 发送方 MAC 地址');
    this.setOutput(true, 'String'); this.setColour(PERIPH_COLORS.esp32);
  });
}

// ==================== Code Generators for All Peripheral Blocks ====================
export function registerPeripheralGenerators(gen, { ORDER, resolvePinExpr, pinIdSuffix, escapeCppString }) {
  const fb = gen.forBlock;

  // --- Serial ---
  fb['ck_serial_begin'] = (b, g) => { g._usedSerial = true; return `Serial.begin(${b.getFieldValue('BAUD') || '115200'});\n`; };
  fb['ck_serial_print'] = (b, g) => {
    g._usedSerial = true;
    const txt = g.valueToCode(b, 'TEXT', ORDER.NONE) || '""';
    return `Serial.${b.getFieldValue('MODE') === 'print' ? 'print' : 'println'}(${txt});\n`;
  };
  fb['ck_serial_write'] = (b, g) => {
    g._usedSerial = true;
    const v = g.valueToCode(b, 'BYTE', ORDER.NONE) || '0';
    return `Serial.write((uint8_t)(${v}));\n`;
  };
  fb['ck_serial_available'] = (_b, g) => { g._usedSerial = true; return ['(Serial.available() > 0)', ORDER.RELATIONAL]; };
  fb['ck_serial_read_string'] = (_b, g) => {
    g._usedSerial = true;
    g.addFunction('ckReadSerialLine', `String ckReadSerialLine() {\n  String s = Serial.readStringUntil('\\n');\n  s.trim();\n  return s;\n}`);
    return ['ckReadSerialLine()', ORDER.ATOMIC];
  };
  fb['ck_serial_read_byte'] = (_b, g) => { g._usedSerial = true; return ['Serial.read()', ORDER.ATOMIC]; };
  fb['ck_serial_parse'] = (b, g) => {
    g._usedSerial = true;
    return [b.getFieldValue('KIND') === 'float' ? 'Serial.parseFloat()' : 'Serial.parseInt()', ORDER.ATOMIC];
  };

  // --- Secondary UART / SoftSerial ---
  const ensureUart2 = (g, rx, tx) => {
    if (g._profile.isEsp32) {
      g.addInclude('HardwareSerial.h');
      g.addGlobal('uart2_obj', 'HardwareSerial ckUart2(2);');
    } else {
      g.addInclude('SoftwareSerial.h');
      g.addGlobal('uart2_obj', `SoftwareSerial ckUart2(${rx}, ${tx});`);
    }
  };
  fb['ck_uart2_init'] = (b, g) => {
    const rx = resolvePinExpr(b.getFieldValue('RX'), g._profile);
    const tx = resolvePinExpr(b.getFieldValue('TX'), g._profile);
    const baud = b.getFieldValue('BAUD') || '9600';
    ensureUart2(g, rx, tx);
    return g._profile.isEsp32 ? `ckUart2.begin(${baud}, SERIAL_8N1, ${rx}, ${tx});\n` : `ckUart2.begin(${baud});\n`;
  };
  fb['ck_uart2_print'] = (b, g) => {
    ensureUart2(g, g._profile.defaultMp3Rx, g._profile.defaultMp3Tx);
    const txt = g.valueToCode(b, 'TEXT', ORDER.NONE) || '""';
    return `ckUart2.${b.getFieldValue('MODE') === 'print' ? 'print' : 'println'}(${txt});\n`;
  };
  fb['ck_uart2_available'] = (_b, g) => {
    ensureUart2(g, g._profile.defaultMp3Rx, g._profile.defaultMp3Tx);
    return ['(ckUart2.available() > 0)', ORDER.RELATIONAL];
  };
  fb['ck_uart2_read_string'] = (_b, g) => {
    ensureUart2(g, g._profile.defaultMp3Rx, g._profile.defaultMp3Tx);
    g.addFunction('ckReadUart2Line', `String ckReadUart2Line() {\n  String s = ckUart2.readStringUntil('\\n');\n  s.trim();\n  return s;\n}`);
    return ['ckReadUart2Line()', ORDER.ATOMIC];
  };

  // --- I2C Wire ---
  fb['ck_i2c_begin'] = (_b, g) => { g.addInclude('Wire.h'); return 'Wire.begin();\n'; };
  fb['ck_i2c_write_reg'] = (b, g) => {
    g.addInclude('Wire.h');
    g.addSetup('wire_begin', 'Wire.begin();');
    const addr = g.valueToCode(b, 'ADDR', ORDER.NONE) || '0x3C';
    const reg = g.valueToCode(b, 'REG', ORDER.NONE) || '0';
    const val = g.valueToCode(b, 'VAL', ORDER.NONE) || '0';
    return `Wire.beginTransmission((uint8_t)(${addr}));\nWire.write((uint8_t)(${reg}));\nWire.write((uint8_t)(${val}));\nWire.endTransmission();\n`;
  };
  fb['ck_i2c_read_reg'] = (b, g) => {
    g.addInclude('Wire.h');
    g.addSetup('wire_begin', 'Wire.begin();');
    g.addFunction('ckI2cReadReg', `int ckI2cReadReg(uint8_t addr, uint8_t reg) {\n  Wire.beginTransmission(addr);\n  Wire.write(reg);\n  Wire.endTransmission(false);\n  if (Wire.requestFrom(addr, (uint8_t)1) == 1) return Wire.read();\n  return -1;\n}`);
    const addr = g.valueToCode(b, 'ADDR', ORDER.NONE) || '0x3C';
    const reg = g.valueToCode(b, 'REG', ORDER.NONE) || '0';
    return [`ckI2cReadReg((uint8_t)(${addr}), (uint8_t)(${reg}))`, ORDER.ATOMIC];
  };

  // --- IRremote v4 ---
  fb['ck_ir_recv_init'] = (b, g) => {
    g.addInclude('IRremote.hpp');
    const pin = resolvePinExpr(b.getFieldValue('PIN'), g._profile);
    return `IrReceiver.begin(${pin}, ENABLE_LED_FEEDBACK);\n`;
  };
  fb['ck_ir_recv_available'] = (_b, g) => { g.addInclude('IRremote.hpp'); return ['IrReceiver.decode()', ORDER.ATOMIC]; };
  fb['ck_ir_recv_code'] = (b, g) => {
    g.addInclude('IRremote.hpp');
    return [b.getFieldValue('KIND') === 'raw' ? '(long)IrReceiver.decodedIRData.decodedRawData' : '(long)IrReceiver.decodedIRData.command', ORDER.ATOMIC];
  };
  fb['ck_ir_recv_resume'] = (_b, g) => { g.addInclude('IRremote.hpp'); return 'IrReceiver.resume();\n'; };
  fb['ck_ir_send_nec'] = (b, g) => {
    g.addInclude('IRremote.hpp');
    const pin = resolvePinExpr(b.getFieldValue('PIN'), g._profile);
    const addr = g.valueToCode(b, 'ADDR', ORDER.NONE) || '0';
    const cmd = g.valueToCode(b, 'CMD', ORDER.NONE) || '1';
    g.addSetup(`ir_send_${pin}`, `IrSender.begin(${pin});`);
    return `IrSender.sendNEC((uint16_t)(${addr}), (uint8_t)(${cmd}), 0);\n`;
  };

  // --- ArduinoJson v7 ---
  fb['ck_json_make'] = (b, g) => {
    g.addInclude('ArduinoJson.h');
    g.addFunction('ckMakeJson2', `String ckMakeJson2(const String& k1, const String& v1, const String& k2, const String& v2) {\n  JsonDocument doc;\n  if (k1.length()) doc[k1] = v1;\n  if (k2.length()) doc[k2] = v2;\n  String out;\n  serializeJson(doc, out);\n  return out;\n}`);
    const k1 = g.valueToCode(b, 'K1', ORDER.NONE) || '"key"';
    const v1 = g.valueToCode(b, 'V1', ORDER.NONE) || '""';
    const k2 = g.valueToCode(b, 'K2', ORDER.NONE) || '""';
    const v2 = g.valueToCode(b, 'V2', ORDER.NONE) || '""';
    return [`ckMakeJson2(String(${k1}), String(${v1}), String(${k2}), String(${v2}))`, ORDER.ATOMIC];
  };
  fb['ck_json_get'] = (b, g) => {
    g.addInclude('ArduinoJson.h');
    const json = g.valueToCode(b, 'JSON', ORDER.NONE) || '"{}"';
    const key = g.valueToCode(b, 'KEY', ORDER.NONE) || '"key"';
    if (b.getFieldValue('KIND') === 'num') {
      g.addFunction('ckJsonGetNum', `float ckJsonGetNum(const String& raw, const String& key) {\n  JsonDocument doc;\n  if (deserializeJson(doc, raw) != DeserializationError::Ok) return 0.0f;\n  return doc[key].as<float>();\n}`);
      return [`ckJsonGetNum(String(${json}), String(${key}))`, ORDER.ATOMIC];
    }
    g.addFunction('ckJsonGetStr', `String ckJsonGetStr(const String& raw, const String& key) {\n  JsonDocument doc;\n  if (deserializeJson(doc, raw) != DeserializationError::Ok) return "";\n  return doc[key].as<String>();\n}`);
    return [`ckJsonGetStr(String(${json}), String(${key}))`, ORDER.ATOMIC];
  };

  // --- Sensors ---
  fb['ck_button_pressed'] = (b, g) => {
    const pin = resolvePinExpr(b.getFieldValue('PIN'), g._profile);
    const high = b.getFieldValue('TRIG') === 'high';
    g.addSetup(`pinMode_btn_${pin}`, `pinMode(${pin}, ${high ? 'INPUT' : 'INPUT_PULLUP'});`);
    return [`(digitalRead(${pin}) == ${high ? 'HIGH' : 'LOW'})`, ORDER.EQUALITY];
  };
  fb['ck_analog_percent'] = (b, g) => {
    const pin = resolvePinExpr(b.getFieldValue('PIN'), g._profile);
    const maxAdc = g._profile.isEsp32 ? 4095 : 1023;
    return [`map(analogRead(${pin}), 0, ${maxAdc}, 0, 100)`, ORDER.ATOMIC];
  };
  fb['ck_ultrasonic_cm'] = (b, g) => {
    const trig = resolvePinExpr(b.getFieldValue('TRIG'), g._profile);
    const echo = resolvePinExpr(b.getFieldValue('ECHO'), g._profile);
    g.addFunction('ckReadUltrasonicCm', `float ckReadUltrasonicCm(int trigPin, int echoPin) {\n  pinMode(trigPin, OUTPUT);\n  pinMode(echoPin, INPUT);\n  digitalWrite(trigPin, LOW);\n  delayMicroseconds(2);\n  digitalWrite(trigPin, HIGH);\n  delayMicroseconds(10);\n  digitalWrite(trigPin, LOW);\n  unsigned long us = pulseIn(echoPin, HIGH, 30000UL);\n  if (us == 0) return -1.0f;\n  return (us * 0.0343f) * 0.5f;\n}`);
    return [`ckReadUltrasonicCm(${trig}, ${echo})`, ORDER.ATOMIC];
  };
  fb['ck_dht_read'] = (b, g) => {
    const model = b.getFieldValue('MODEL') || 'DHT11';
    const pin = resolvePinExpr(b.getFieldValue('PIN'), g._profile);
    const obj = `ckDht_${pinIdSuffix(pin)}`;
    g.addInclude('DHT.h');
    g.addGlobal(`dht_${obj}`, `DHT ${obj}(${pin}, ${model});`);
    g.addSetup(`dht_begin_${obj}`, `${obj}.begin();`);
    return [b.getFieldValue('METRIC') === 'hum' ? `${obj}.readHumidity()` : `${obj}.readTemperature()`, ORDER.ATOMIC];
  };
  fb['ck_ds18b20_read'] = (b, g) => {
    const pin = resolvePinExpr(b.getFieldValue('PIN'), g._profile);
    const sfx = pinIdSuffix(pin);
    g.addInclude('OneWire.h'); g.addInclude('DallasTemperature.h');
    g.addGlobal(`ow_${sfx}`, `OneWire ckOneWire_${sfx}(${pin});\nDallasTemperature ckDs18_${sfx}(&ckOneWire_${sfx});`);
    g.addSetup(`ds18_begin_${sfx}`, `ckDs18_${sfx}.begin();`);
    g.addFunction(`ds18_read_${sfx}`, `float ckReadDS18B20_${sfx}() {\n  ckDs18_${sfx}.requestTemperatures();\n  return ckDs18_${sfx}.getTempCByIndex(0);\n}`);
    return [`ckReadDS18B20_${sfx}()`, ORDER.ATOMIC];
  };
  fb['ck_bme280_read'] = (b, g) => {
    g.addInclude('Wire.h'); g.addInclude('Adafruit_BME280.h');
    g.addGlobal('bme280_obj', 'Adafruit_BME280 ckBme;');
    g.addSetup('bme280_begin', 'Wire.begin();\nif (!ckBme.begin(0x76)) ckBme.begin(0x77);');
    const m = b.getFieldValue('METRIC');
    if (m === 'hum') return ['ckBme.readHumidity()', ORDER.ATOMIC];
    if (m === 'press') return ['(ckBme.readPressure() / 100.0f)', ORDER.ATOMIC];
    if (m === 'alt') return ['ckBme.readAltitude(1013.25f)', ORDER.ATOMIC];
    return ['ckBme.readTemperature()', ORDER.ATOMIC];
  };
  fb['ck_aht20_read'] = (b, g) => {
    g.addInclude('Wire.h'); g.addInclude('Adafruit_AHTX0.h');
    g.addGlobal('aht_obj', 'Adafruit_AHTX0 ckAht;');
    g.addSetup('aht_begin', 'Wire.begin();\nckAht.begin();');
    g.addFunction('ckReadAht', `float ckReadAht(bool hum) {\n  sensors_event_t h, t;\n  ckAht.getEvent(&h, &t);\n  return hum ? h.relative_humidity : t.temperature;\n}`);
    return [`ckReadAht(${b.getFieldValue('METRIC') === 'hum' ? 'true' : 'false'})`, ORDER.ATOMIC];
  };
  fb['ck_bh1750_read'] = (_b, g) => {
    g.addInclude('Wire.h'); g.addInclude('BH1750.h');
    g.addGlobal('bh1750_obj', 'BH1750 ckLightMeter;');
    g.addSetup('bh1750_begin', 'Wire.begin();\nckLightMeter.begin();');
    return ['ckLightMeter.readLightLevel()', ORDER.ATOMIC];
  };
  fb['ck_mlx90614_read'] = (b, g) => {
    g.addInclude('Wire.h'); g.addInclude('Adafruit_MLX90614.h');
    g.addGlobal('mlx_obj', 'Adafruit_MLX90614 ckMlx = Adafruit_MLX90614();');
    g.addSetup('mlx_begin', 'Wire.begin();\nckMlx.begin();');
    return [b.getFieldValue('KIND') === 'amb' ? 'ckMlx.readAmbientTempC()' : 'ckMlx.readObjectTempC()', ORDER.ATOMIC];
  };
  fb['ck_mpu6050_read'] = (b, g) => {
    g.addInclude('Wire.h'); g.addInclude('MPU6050_tockn.h');
    g.addGlobal('mpu_obj', 'MPU6050 ckMpu(Wire);');
    g.addSetup('mpu_begin', 'Wire.begin();\nckMpu.begin();\nckMpu.calcGyroOffsets(false);');
    g.addLoopAuto('mpu_update', 'ckMpu.update();');
    const map = { ax: 'getAngleX()', ay: 'getAngleY()', az: 'getAngleZ()', accx: 'getAccX()', accy: 'getAccY()', accz: 'getAccZ()' };
    return [`ckMpu.${map[b.getFieldValue('AXIS')] || 'getAngleX()'}`, ORDER.ATOMIC];
  };
  fb['ck_vl53l0x_read'] = (_b, g) => {
    g.addInclude('Wire.h'); g.addInclude('Adafruit_VL53L0X.h');
    g.addGlobal('vl53_obj', 'Adafruit_VL53L0X ckLox;');
    g.addSetup('vl53_begin', 'Wire.begin();\nckLox.begin();');
    g.addFunction('ckReadVl53Mm', `int ckReadVl53Mm() {\n  VL53L0X_RangingMeasurementData_t m;\n  ckLox.rangingTest(&m, false);\n  return (m.RangeStatus != 4) ? (int)m.RangeMilliMeter : -1;\n}`);
    return ['ckReadVl53Mm()', ORDER.ATOMIC];
  };
  fb['ck_hx711_init'] = (b, g) => {
    g.addInclude('HX711.h');
    g.addGlobal('hx711_obj', 'HX711 ckScale;');
    const dout = resolvePinExpr(b.getFieldValue('DOUT'), g._profile);
    const sck = resolvePinExpr(b.getFieldValue('SCK'), g._profile);
    const scale = g.valueToCode(b, 'SCALE', ORDER.NONE) || '420.0f';
    return `ckScale.begin(${dout}, ${sck});\nckScale.set_scale(${scale});\nckScale.tare();\n`;
  };
  fb['ck_hx711_read'] = (_b, g) => {
    g.addInclude('HX711.h'); g.addGlobal('hx711_obj', 'HX711 ckScale;');
    return ['ckScale.get_units(5)', ORDER.ATOMIC];
  };
  fb['ck_rfid_init'] = (b, g) => {
    g.addInclude('SPI.h'); g.addInclude('MFRC522.h');
    const ss = resolvePinExpr(b.getFieldValue('SS'), g._profile);
    const rst = resolvePinExpr(b.getFieldValue('RST'), g._profile);
    g.addGlobal('rfid_obj', `MFRC522 ckRfid(${ss}, ${rst});`);
    return 'SPI.begin();\nckRfid.PCD_Init();\n';
  };
  fb['ck_rfid_read_uid'] = (_b, g) => {
    g.addInclude('SPI.h'); g.addInclude('MFRC522.h');
    g.addGlobal('rfid_obj', `MFRC522 ckRfid(${g._profile.isEsp32 ? 5 : 10}, ${g._profile.isEsp32 ? 4 : 9});`);
    g.addFunction('ckReadRfidUid', `String ckReadRfidUid() {\n  if (!ckRfid.PICC_IsNewCardPresent() || !ckRfid.PICC_ReadCardSerial()) return "";\n  String uid = "";\n  for (byte i = 0; i < ckRfid.uid.size; i++) {\n    if (ckRfid.uid.uidByte[i] < 0x10) uid += "0";\n    uid += String(ckRfid.uid.uidByte[i], HEX);\n  }\n  uid.toUpperCase();\n  ckRfid.PICC_HaltA();\n  return uid;\n}`);
    return ['ckReadRfidUid()', ORDER.ATOMIC];
  };
  fb['ck_rtc_get'] = (b, g) => {
    g.addInclude('Wire.h'); g.addInclude('RTClib.h');
    g.addGlobal('rtc_obj', 'RTC_DS3231 ckRtc;');
    g.addSetup('rtc_begin', 'Wire.begin();\nckRtc.begin();');
    const part = b.getFieldValue('PART') || 'hour';
    return [`ckRtc.now().${part}()`, ORDER.ATOMIC];
  };
  fb['ck_tcs34725_read'] = (b, g) => {
    g.addInclude('Wire.h'); g.addInclude('Adafruit_TCS34725.h');
    g.addGlobal('tcs_obj', 'Adafruit_TCS34725 ckTcs(TCS34725_INTEGRATIONTIME_50MS, TCS34725_GAIN_4X);');
    g.addSetup('tcs_begin', 'Wire.begin();\nckTcs.begin();');
    g.addFunction('ckReadColorCh', `uint16_t ckReadColorCh(char ch) {\n  uint16_t r, g, b, c;\n  ckTcs.getRawData(&r, &g, &b, &c);\n  if (ch == 'r') return r;\n  if (ch == 'g') return g;\n  if (ch == 'b') return b;\n  return c;\n}`);
    return [`ckReadColorCh('${b.getFieldValue('CH') || 'r'}')`, ORDER.ATOMIC];
  };

  // --- Actuators & Motors ---
  fb['ck_servo_write'] = (b, g) => {
    const pin = resolvePinExpr(b.getFieldValue('PIN'), g._profile);
    const angle = g.valueToCode(b, 'ANGLE', ORDER.NONE) || '90';
    const obj = `ckServo_${pinIdSuffix(pin)}`;
    g.addInclude(g._profile.servoHeader);
    g.addGlobal(`servo_${obj}`, `Servo ${obj};`);
    g.addSetup(`servo_attach_${obj}`, `${obj}.attach(${pin});`);
    return `${obj}.write(constrain((int)(${angle}), 0, 180));\n`;
  };
  fb['ck_servo_detach'] = (b, g) => {
    const pin = resolvePinExpr(b.getFieldValue('PIN'), g._profile);
    const obj = `ckServo_${pinIdSuffix(pin)}`;
    g.addInclude(g._profile.servoHeader);
    g.addGlobal(`servo_${obj}`, `Servo ${obj};`);
    return `${obj}.detach();\n`;
  };
  fb['ck_pca9685_servo'] = (b, g) => {
    g.addInclude('Wire.h'); g.addInclude('Adafruit_PWMServoDriver.h');
    g.addGlobal('pca9685_obj', 'Adafruit_PWMServoDriver ckPwm = Adafruit_PWMServoDriver(0x40);');
    g.addSetup('pca9685_begin', 'Wire.begin();\nckPwm.begin();\nckPwm.setPWMFreq(50);');
    const ch = g.valueToCode(b, 'CH', ORDER.NONE) || '0';
    const ang = g.valueToCode(b, 'ANGLE', ORDER.NONE) || '90';
    return `ckPwm.setPWM(constrain((int)(${ch}), 0, 15), 0, map(constrain((int)(${ang}), 0, 180), 0, 180, 102, 512));\n`;
  };
  const ensureMotorHelper = (g) => {
    g.addFunction('ckSetDcMotor', `void ckSetDcMotor(int p1, int p2, int spd) {\n  pinMode(p1, OUTPUT);\n  pinMode(p2, OUTPUT);\n  spd = constrain(spd, -255, 255);\n  if (spd > 0) { analogWrite(p1, spd); analogWrite(p2, 0); }\n  else if (spd < 0) { analogWrite(p1, 0); analogWrite(p2, -spd); }\n  else { analogWrite(p1, 0); analogWrite(p2, 0); }\n}`);
  };
  fb['ck_dc_motor'] = (b, g) => {
    ensureMotorHelper(g);
    const p1 = resolvePinExpr(b.getFieldValue('IN1'), g._profile);
    const p2 = resolvePinExpr(b.getFieldValue('IN2'), g._profile);
    const spd = g.valueToCode(b, 'SPEED', ORDER.NONE) || '180';
    return `ckSetDcMotor(${p1}, ${p2}, (int)(${spd}));\n`;
  };
  fb['ck_car_move'] = (b, g) => {
    ensureMotorHelper(g);
    const l1 = resolvePinExpr(b.getFieldValue('L1'), g._profile);
    const l2 = resolvePinExpr(b.getFieldValue('L2'), g._profile);
    const r1 = resolvePinExpr(b.getFieldValue('R1'), g._profile);
    const r2 = resolvePinExpr(b.getFieldValue('R2'), g._profile);
    const spd = g.valueToCode(b, 'SPEED', ORDER.NONE) || '180';
    const d = b.getFieldValue('DIR');
    if (d === 'stop') return `ckSetDcMotor(${l1}, ${l2}, 0);\nckSetDcMotor(${r1}, ${r2}, 0);\n`;
    if (d === 'back') return `ckSetDcMotor(${l1}, ${l2}, -(int)(${spd}));\nckSetDcMotor(${r1}, ${r2}, -(int)(${spd}));\n`;
    if (d === 'left') return `ckSetDcMotor(${l1}, ${l2}, -(int)(${spd}));\nckSetDcMotor(${r1}, ${r2}, (int)(${spd}));\n`;
    if (d === 'right') return `ckSetDcMotor(${l1}, ${l2}, (int)(${spd}));\nckSetDcMotor(${r1}, ${r2}, -(int)(${spd}));\n`;
    return `ckSetDcMotor(${l1}, ${l2}, (int)(${spd}));\nckSetDcMotor(${r1}, ${r2}, (int)(${spd}));\n`;
  };
  fb['ck_stepper_init'] = (b, g) => {
    g.addInclude('Stepper.h');
    const steps = g.valueToCode(b, 'STEPS', ORDER.NONE) || '2048';
    const p1 = resolvePinExpr(b.getFieldValue('P1'), g._profile);
    const p2 = resolvePinExpr(b.getFieldValue('P2'), g._profile);
    const p3 = resolvePinExpr(b.getFieldValue('P3'), g._profile);
    const p4 = resolvePinExpr(b.getFieldValue('P4'), g._profile);
    const rpm = g.valueToCode(b, 'RPM', ORDER.NONE) || '10';
    g.addGlobal('stepper_obj', `Stepper ckStepper(${steps}, ${p1}, ${p3}, ${p2}, ${p4});`);
    return `ckStepper.setSpeed(${rpm});\n`;
  };
  fb['ck_stepper_step'] = (b, g) => {
    g.addInclude('Stepper.h');
    g.addGlobal('stepper_obj', 'Stepper ckStepper(2048, 8, 10, 9, 11);');
    const s = g.valueToCode(b, 'STEPS', ORDER.NONE) || '512';
    return `ckStepper.step((int)(${s}));\n`;
  };
  fb['ck_relay_set'] = (b, g) => {
    const pin = resolvePinExpr(b.getFieldValue('PIN'), g._profile);
    const on = b.getFieldValue('STATE') === 'on';
    const activeHigh = b.getFieldValue('ACTIVE') === 'high';
    const level = (on === activeHigh) ? 'HIGH' : 'LOW';
    g.addSetup(`pinMode_out_${pin}`, `pinMode(${pin}, OUTPUT);`);
    return `digitalWrite(${pin}, ${level});\n`;
  };
  fb['ck_buzzer_note'] = (b, g) => {
    const pin = resolvePinExpr(b.getFieldValue('PIN'), g._profile);
    const freq = b.getFieldValue('FREQ') || '523';
    const ms = b.getFieldValue('MS') || '250';
    return `tone(${pin}, ${freq}, ${ms});\ndelay(${ms});\n`;
  };
  const ensureDfPlayer = (g, rx, tx) => {
    g.addInclude('DFRobotDFPlayerMini.h');
    if (g._profile.isEsp32) {
      g.addInclude('HardwareSerial.h');
      g.addGlobal('dfp_serial', 'HardwareSerial ckMp3Serial(1);');
    } else {
      g.addInclude('SoftwareSerial.h');
      g.addGlobal('dfp_serial', `SoftwareSerial ckMp3Serial(${rx}, ${tx});`);
    }
    g.addGlobal('dfp_obj', 'DFRobotDFPlayerMini ckMp3;');
  };
  fb['ck_dfplayer_init'] = (b, g) => {
    const rx = resolvePinExpr(b.getFieldValue('RX'), g._profile);
    const tx = resolvePinExpr(b.getFieldValue('TX'), g._profile);
    const vol = g.valueToCode(b, 'VOL', ORDER.NONE) || '20';
    ensureDfPlayer(g, rx, tx);
    const beginSerial = g._profile.isEsp32 ? `ckMp3Serial.begin(9600, SERIAL_8N1, ${rx}, ${tx});` : 'ckMp3Serial.begin(9600);';
    return `${beginSerial}\nif (ckMp3.begin(ckMp3Serial)) {\n  ckMp3.volume(constrain((int)(${vol}), 0, 30));\n}\n`;
  };
  fb['ck_dfplayer_cmd'] = (b, g) => {
    if (!g._hasDfPlayerInit) ensureDfPlayer(g, g._profile.defaultMp3Rx, g._profile.defaultMp3Tx);
    const cmd = b.getFieldValue('CMD') || 'play';
    const arg = g.valueToCode(b, 'ARG', ORDER.NONE) || '1';
    if (cmd === 'volume') return `ckMp3.volume(constrain((int)(${arg}), 0, 30));\n`;
    if (cmd === 'pause') return 'ckMp3.pause();\n';
    if (cmd === 'start') return 'ckMp3.start();\n';
    if (cmd === 'next') return 'ckMp3.next();\n';
    return `ckMp3.play(${arg});\n`;
  };

  // --- Display & LED ---
  const ensureNeoPixel = (g, pin, count, bright = '50') => {
    g.addInclude('Adafruit_NeoPixel.h');
    g.addGlobal('neopixel_obj', `Adafruit_NeoPixel ckPixels(${count}, ${pin}, NEO_GRB + NEO_KHZ800);`);
    g.addSetup('neopixel_begin', `ckPixels.begin();\nckPixels.setBrightness(${bright});\nckPixels.show();`);
  };
  fb['ck_neopixel_init'] = (b, g) => {
    const pin = resolvePinExpr(b.getFieldValue('PIN'), g._profile);
    const count = g.valueToCode(b, 'COUNT', ORDER.NONE) || '1';
    const bright = g.valueToCode(b, 'BRIGHT', ORDER.NONE) || '50';
    g.addInclude('Adafruit_NeoPixel.h');
    g.addGlobal('neopixel_obj', `Adafruit_NeoPixel ckPixels(${count}, ${pin}, NEO_GRB + NEO_KHZ800);`);
    return `ckPixels.begin();\nckPixels.setBrightness(constrain((int)(${bright}), 0, 255));\nckPixels.show();\n`;
  };
  fb['ck_neopixel_set_preset'] = (b, g) => {
    if (!g._hasNeoPixelInit) ensureNeoPixel(g, g._profile.defaultRgbPin || '48', '1');
    const idx = g.valueToCode(b, 'IDX', ORDER.NONE) || '0';
    return `ckPixels.setPixelColor(${idx}, ckPixels.Color(${b.getFieldValue('COLOR') || '255, 0, 0'}));\nckPixels.show();\n`;
  };
  fb['ck_neopixel_set_rgb'] = (b, g) => {
    if (!g._hasNeoPixelInit) ensureNeoPixel(g, g._profile.defaultRgbPin || '48', '1');
    const idx = g.valueToCode(b, 'IDX', ORDER.NONE) || '0';
    const r = g.valueToCode(b, 'R', ORDER.NONE) || '255';
    const gr = g.valueToCode(b, 'G', ORDER.NONE) || '0';
    const bl = g.valueToCode(b, 'B', ORDER.NONE) || '128';
    return `ckPixels.setPixelColor(${idx}, ckPixels.Color(constrain((int)(${r}), 0, 255), constrain((int)(${gr}), 0, 255), constrain((int)(${bl}), 0, 255)));\nckPixels.show();\n`;
  };
  fb['ck_neopixel_hsv'] = (b, g) => {
    if (!g._hasNeoPixelInit) ensureNeoPixel(g, g._profile.defaultRgbPin || '48', '1');
    const idx = g.valueToCode(b, 'IDX', ORDER.NONE) || '0';
    const hue = g.valueToCode(b, 'HUE', ORDER.NONE) || '0';
    return `ckPixels.setPixelColor(${idx}, ckPixels.gamma32(ckPixels.ColorHSV((uint16_t)(${hue}))));\nckPixels.show();\n`;
  };
  fb['ck_neopixel_fill'] = (b, g) => {
    if (!g._hasNeoPixelInit) ensureNeoPixel(g, g._profile.defaultRgbPin || '48', '1');
    return `ckPixels.fill(ckPixels.Color(${b.getFieldValue('COLOR') || '0, 0, 0'}));\nckPixels.show();\n`;
  };

  const ensureOled = (g, addr = '0x3C') => {
    const sh = g._oledDriver === 'SH1106';
    g.addInclude('Wire.h'); g.addInclude('Adafruit_GFX.h');
    g.addInclude(sh ? 'Adafruit_SH110X.h' : 'Adafruit_SSD1306.h');
    g.addGlobal('oled_obj', `${sh ? 'Adafruit_SH1106G' : 'Adafruit_SSD1306'} ckOled(128, 64, &Wire, -1);`);
    const begin = sh ? `ckOled.begin(${addr}, true);` : `ckOled.begin(SSD1306_SWITCHCAPVCC, ${addr});`;
    const code = `Wire.begin();\n${begin}\nckOled.clearDisplay();\nckOled.setTextColor(${sh ? 'SH110X_WHITE' : 'SSD1306_WHITE'});`;
    if (!g._hasOledInit) g.addSetup('oled_begin', code);
    return code;
  };
  fb['ck_oled_init'] = (b, g) => {
    const addr = b.getFieldValue('ADDR') || '0x3C';
    return ensureOled(g, addr) + '\nckOled.display();\n';
  };
  fb['ck_oled_clear'] = (_b, g) => { ensureOled(g); return 'ckOled.clearDisplay();\n'; };
  fb['ck_oled_text'] = (b, g) => {
    ensureOled(g);
    const x = g.valueToCode(b, 'X', ORDER.NONE) || '0';
    const y = g.valueToCode(b, 'Y', ORDER.NONE) || '0';
    const sz = b.getFieldValue('SIZE') || '1';
    const txt = g.valueToCode(b, 'TEXT', ORDER.NONE) || '""';
    return `ckOled.setTextSize(${sz});\nckOled.setCursor(${x}, ${y});\nckOled.print(${txt});\n`;
  };
  fb['ck_oled_shape'] = (b, g) => {
    ensureOled(g);
    const sh = b.getFieldValue('SHAPE');
    const A = g.valueToCode(b, 'A', ORDER.NONE) || '0';
    const B = g.valueToCode(b, 'B', ORDER.NONE) || '0';
    const C = g.valueToCode(b, 'C', ORDER.NONE) || '20';
    const D = g.valueToCode(b, 'D', ORDER.NONE) || '20';
    const white = g._oledDriver === 'SH1106' ? 'SH110X_WHITE' : 'SSD1306_WHITE';
    if (sh === 'line') return `ckOled.drawLine(${A}, ${B}, ${C}, ${D}, ${white});\n`;
    if (sh === 'rect') return `ckOled.drawRect(${A}, ${B}, ${C}, ${D}, ${white});\n`;
    if (sh === 'fillRect') return `ckOled.fillRect(${A}, ${B}, ${C}, ${D}, ${white});\n`;
    if (sh === 'circle') return `ckOled.drawCircle(${A}, ${B}, ${C}, ${white});\n`;
    return `ckOled.fillCircle(${A}, ${B}, ${C}, ${white});\n`;
  };
  fb['ck_oled_show'] = (_b, g) => { ensureOled(g); return 'ckOled.display();\n'; };

  // LCD1602 I2C
  const ensureLcd = (g, addr = '0x27') => {
    g.addInclude('Wire.h'); g.addInclude('LiquidCrystal_I2C.h');
    g.addGlobal('lcd_obj', `LiquidCrystal_I2C ckLcd(${addr}, 16, 2);`);
  };
  fb['ck_lcd1602_init'] = (b, g) => {
    ensureLcd(g, b.getFieldValue('ADDR') || '0x27');
    return 'ckLcd.init();\nckLcd.backlight();\nckLcd.clear();\n';
  };
  fb['ck_lcd1602_print'] = (b, g) => {
    ensureLcd(g);
    const col = g.valueToCode(b, 'COL', ORDER.NONE) || '0';
    const row = g.valueToCode(b, 'ROW', ORDER.NONE) || '0';
    const txt = g.valueToCode(b, 'TEXT', ORDER.NONE) || '""';
    return `ckLcd.setCursor(${col}, ${row});\nckLcd.print(${txt});\n`;
  };
  fb['ck_lcd1602_clear'] = (_b, g) => { ensureLcd(g); return 'ckLcd.clear();\n'; };

  // TM1637 4-digit display
  fb['ck_tm1637_init'] = (b, g) => {
    g.addInclude('TM1637TinyDisplay.h');
    const clk = resolvePinExpr(b.getFieldValue('CLK'), g._profile);
    const dio = resolvePinExpr(b.getFieldValue('DIO'), g._profile);
    g.addGlobal('tm1637_obj', `TM1637TinyDisplay ckSeg(${clk}, ${dio});`);
    return 'ckSeg.begin();\nckSeg.setBrightness(6);\n';
  };
  fb['ck_tm1637_show'] = (b, g) => {
    g.addInclude('TM1637TinyDisplay.h');
    g.addGlobal('tm1637_obj', `TM1637TinyDisplay ckSeg(${g._profile.defaultTrigPin}, ${g._profile.defaultEchoPin});`);
    const num = g.valueToCode(b, 'NUM', ORDER.NONE) || '0';
    const dots = b.getFieldValue('DOTS') || '0';
    return `ckSeg.showNumberDec((int)(${num}), ${dots}, ${dots !== '0' ? 'true' : 'false'});\n`;
  };
  fb['ck_tm1637_clear'] = (_b, g) => {
    g.addInclude('TM1637TinyDisplay.h');
    g.addGlobal('tm1637_obj', `TM1637TinyDisplay ckSeg(${g._profile.defaultTrigPin}, ${g._profile.defaultEchoPin});`);
    return 'ckSeg.clear();\n';
  };

  // MAX7219 8x8 Matrix
  fb['ck_max7219_init'] = (b, g) => {
    g.addInclude('LedControl.h');
    const din = resolvePinExpr(b.getFieldValue('DIN'), g._profile);
    const clk = resolvePinExpr(b.getFieldValue('CLK'), g._profile);
    const cs = resolvePinExpr(b.getFieldValue('CS'), g._profile);
    g.addGlobal('max7219_obj', `LedControl ckMatrix(${din}, ${clk}, ${cs}, 1);`);
    return 'ckMatrix.shutdown(0, false);\nckMatrix.setIntensity(0, 6);\nckMatrix.clearDisplay(0);\n';
  };
  fb['ck_max7219_led'] = (b, g) => {
    g.addInclude('LedControl.h');
    g.addGlobal('max7219_obj', 'LedControl ckMatrix(11, 13, 10, 1);');
    const r = g.valueToCode(b, 'ROW', ORDER.NONE) || '0';
    const c = g.valueToCode(b, 'COL', ORDER.NONE) || '0';
    return `ckMatrix.setLed(0, constrain((int)(${r}), 0, 7), constrain((int)(${c}), 0, 7), ${b.getFieldValue('ON') || 'true'});\n`;
  };
  fb['ck_max7219_preset'] = (b, g) => {
    g.addInclude('LedControl.h');
    g.addGlobal('max7219_obj', 'LedControl ckMatrix(11, 13, 10, 1);');
    g.addFunction('ckMatrixDraw8', `void ckMatrixDraw8(const byte rows[8]) {\n  for (int i = 0; i < 8; i++) ckMatrix.setRow(0, i, rows[i]);\n}`);
    const pats = {
      smile: '{0x3C,0x42,0xA5,0x81,0xA5,0x99,0x42,0x3C}',
      heart: '{0x00,0x66,0xFF,0xFF,0xFF,0x7E,0x3C,0x18}',
      up: '{0x18,0x3C,0x7E,0xDB,0x18,0x18,0x18,0x18}',
      check: '{0x00,0x01,0x03,0x06,0x8C,0xD8,0x70,0x20}',
      cross: '{0x81,0x42,0x24,0x18,0x18,0x24,0x42,0x81}',
      clear: '{0x00,0x00,0x00,0x00,0x00,0x00,0x00,0x00}',
    };
    const key = b.getFieldValue('PAT') || 'smile';
    g.addGlobal(`mat_pat_${key}`, `const byte ckPat_${key}[8] = ${pats[key] || pats.clear};`);
    return `ckMatrixDraw8(ckPat_${key});\n`;
  };

  // --- Storage (EEPROM on AVR / Preferences NVS on ESP32) ---
  const ensureStorage = (g) => {
    if (g._profile.isEsp32) {
      g.addInclude('Preferences.h');
      g.addGlobal('prefs_obj', 'Preferences ckPrefs;');
      g.addSetup('prefs_begin', 'ckPrefs.begin("ck_store", false);');
      g.addFunction('ckStoreWriteInt', `void ckStoreWriteInt(int slot, long val) {\n  String k = "s" + String(constrain(slot, 0, 31));\n  ckPrefs.putLong(k.c_str(), val);\n}`);
      g.addFunction('ckStoreReadInt', `long ckStoreReadInt(int slot) {\n  String k = "s" + String(constrain(slot, 0, 31));\n  return ckPrefs.getLong(k.c_str(), 0);\n}`);
    } else {
      g.addInclude('EEPROM.h');
      g.addFunction('ckStoreWriteInt', `void ckStoreWriteInt(int slot, long val) {\n  EEPROM.put(constrain(slot, 0, 31) * (int)sizeof(long), val);\n}`);
      g.addFunction('ckStoreReadInt', `long ckStoreReadInt(int slot) {\n  long val = 0;\n  EEPROM.get(constrain(slot, 0, 31) * (int)sizeof(long), val);\n  return val;\n}`);
    }
  };
  fb['ck_storage_write_int'] = (b, g) => {
    ensureStorage(g);
    const slot = g.valueToCode(b, 'SLOT', ORDER.NONE) || '0';
    const val = g.valueToCode(b, 'VAL', ORDER.NONE) || '0';
    return `ckStoreWriteInt((int)(${slot}), (long)(${val}));\n`;
  };
  fb['ck_storage_read_int'] = (b, g) => {
    ensureStorage(g);
    const slot = g.valueToCode(b, 'SLOT', ORDER.NONE) || '0';
    return [`ckStoreReadInt((int)(${slot}))`, ORDER.ATOMIC];
  };

  // --- ESP32 WiFi / NTP / HTTP / MQTT / WebServer ---
  fb['ck_wifi_connect'] = (b, g) => {
    if (!g._profile.isEsp32) return '// [提示] WiFi 积木仅支持 ESP32 系列\n';
    g._usedSerial = true; g.addInclude('WiFi.h');
    const ssid = g.valueToCode(b, 'SSID', ORDER.NONE) || '"MyWiFi"';
    const pass = g.valueToCode(b, 'PASS', ORDER.NONE) || '"12345678"';
    g.addFunction('ckConnectWiFi', `void ckConnectWiFi(const String& ssid, const String& pass) {\n  WiFi.mode(WIFI_STA);\n  WiFi.begin(ssid.c_str(), pass.c_str());\n  unsigned long startMs = millis();\n  while (WiFi.status() != WL_CONNECTED && millis() - startMs < 10000UL) {\n    delay(250);\n  }\n  if (WiFi.status() == WL_CONNECTED) {\n    Serial.print("[WiFi] Connected IP: ");\n    Serial.println(WiFi.localIP());\n  } else {\n    Serial.println("[WiFi] Connect timeout");\n  }\n}`);
    return `ckConnectWiFi(String(${ssid}), String(${pass}));\n`;
  };
  fb['ck_wifi_ap'] = (b, g) => {
    if (!g._profile.isEsp32) return '// [提示] WiFi 热点积木仅支持 ESP32 系列\n';
    g._usedSerial = true; g.addInclude('WiFi.h');
    const ssid = g.valueToCode(b, 'SSID', ORDER.NONE) || '"CK-ESP32"';
    const pass = g.valueToCode(b, 'PASS', ORDER.NONE) || '"12345678"';
    return `WiFi.mode(WIFI_AP);\nWiFi.softAP(String(${ssid}).c_str(), String(${pass}).c_str());\nSerial.print("[AP] IP: ");\nSerial.println(WiFi.softAPIP());\n`;
  };
  fb['ck_wifi_connected'] = (_b, g) => (!g._profile.isEsp32 ? ['false', ORDER.ATOMIC] : (g.addInclude('WiFi.h'), ['(WiFi.status() == WL_CONNECTED)', ORDER.RELATIONAL]));
  fb['ck_wifi_ip'] = (_b, g) => (!g._profile.isEsp32 ? ['String("0.0.0.0")', ORDER.ATOMIC] : (g.addInclude('WiFi.h'), ['(WiFi.getMode() == WIFI_AP ? WiFi.softAPIP().toString() : WiFi.localIP().toString())', ORDER.ATOMIC]));
  fb['ck_wifi_rssi'] = (_b, g) => (!g._profile.isEsp32 ? ['0', ORDER.ATOMIC] : (g.addInclude('WiFi.h'), ['WiFi.RSSI()', ORDER.ATOMIC]));

  // NTP
  fb['ck_ntp_sync'] = (_b, g) => {
    if (!g._profile.isEsp32) return '// [提示] NTP 仅支持 ESP32\n';
    g.addInclude('time.h');
    return 'configTime(8 * 3600, 0, "ntp.aliyun.com", "pool.ntp.org");\n';
  };
  fb['ck_ntp_get'] = (b, g) => {
    if (!g._profile.isEsp32) return ['String("00:00:00")', ORDER.ATOMIC];
    g.addInclude('time.h');
    const part = b.getFieldValue('PART') || 'hms';
    if (part === 'hms' || part === 'ymd') {
      g.addFunction('ckNtpStr', `String ckNtpStr(bool isDate) {\n  struct tm ti;\n  if (!getLocalTime(&ti, 200)) return isDate ? "0000-00-00" : "00:00:00";\n  char buf[16];\n  strftime(buf, sizeof(buf), isDate ? "%Y-%m-%d" : "%H:%M:%S", &ti);\n  return String(buf);\n}`);
      return [`ckNtpStr(${part === 'ymd' ? 'true' : 'false'})`, ORDER.ATOMIC];
    }
    g.addFunction('ckNtpPart', `int ckNtpPart(int kind) {\n  struct tm ti;\n  if (!getLocalTime(&ti, 200)) return 0;\n  if (kind == 0) return ti.tm_hour;\n  if (kind == 1) return ti.tm_min;\n  return ti.tm_sec;\n}`);
    const k = part === 'hour' ? 0 : part === 'min' ? 1 : 2;
    return [`ckNtpPart(${k})`, ORDER.ATOMIC];
  };

  // HTTPClient
  fb['ck_http_get'] = (b, g) => {
    if (!g._profile.isEsp32) return ['String("")', ORDER.ATOMIC];
    g.addInclude('WiFi.h'); g.addInclude('HTTPClient.h');
    g.addFunction('ckHttpGet', `String ckHttpGet(const String& url) {\n  HTTPClient http;\n  http.begin(url);\n  int code = http.GET();\n  String body = code > 0 ? http.getString() : "";\n  http.end();\n  return body;\n}`);
    const url = g.valueToCode(b, 'URL', ORDER.NONE) || '"http://example.com"';
    return [`ckHttpGet(String(${url}))`, ORDER.ATOMIC];
  };
  fb['ck_http_post'] = (b, g) => {
    if (!g._profile.isEsp32) return ['String("")', ORDER.ATOMIC];
    g.addInclude('WiFi.h'); g.addInclude('HTTPClient.h');
    g.addFunction('ckHttpPost', `String ckHttpPost(const String& url, const String& payload) {\n  HTTPClient http;\n  http.begin(url);\n  http.addHeader("Content-Type", "application/json");\n  int code = http.POST(payload);\n  String body = code > 0 ? http.getString() : "";\n  http.end();\n  return body;\n}`);
    const url = g.valueToCode(b, 'URL', ORDER.NONE) || '"http://example.com"';
    const body = g.valueToCode(b, 'BODY', ORDER.NONE) || '"{}"';
    return [`ckHttpPost(String(${url}), String(${body}))`, ORDER.ATOMIC];
  };

  // MQTT (PubSubClient)
  const ensureMqtt = (g) => {
    g.addInclude('WiFi.h'); g.addInclude('PubSubClient.h');
    g.addGlobal('mqtt_objs', 'WiFiClient ckMqttNet;\nPubSubClient ckMqtt(ckMqttNet);\nString ckMqttLastPayload = "";\nString ckMqttClientId = "ck-esp32";');
    g.addLoopAuto('mqtt_loop', 'if (ckMqtt.connected()) ckMqtt.loop();');
  };
  fb['ck_mqtt_connect'] = (b, g) => {
    if (!g._profile.isEsp32) return '// [提示] MQTT 仅支持 ESP32\n';
    ensureMqtt(g);
    const host = g.valueToCode(b, 'HOST', ORDER.NONE) || '"broker.emqx.io"';
    const port = g.valueToCode(b, 'PORT', ORDER.NONE) || '1883';
    const cid = g.valueToCode(b, 'CID', ORDER.NONE) || '"ck-esp32"';
    g._hasMqttConnect = true;
    return `ckMqttClientId = String(${cid});\nckMqtt.setServer(String(${host}).c_str(), (uint16_t)(${port}));\nckMqtt.connect(ckMqttClientId.c_str());\n`;
  };
  fb['ck_mqtt_publish'] = (b, g) => {
    if (!g._profile.isEsp32) return '// [提示] MQTT 仅支持 ESP32\n';
    ensureMqtt(g);
    const topic = g.valueToCode(b, 'TOPIC', ORDER.NONE) || '"ck/demo"';
    const msg = g.valueToCode(b, 'MSG', ORDER.NONE) || '""';
    return `if (ckMqtt.connected()) ckMqtt.publish(String(${topic}).c_str(), String(${msg}).c_str());\n`;
  };
  fb['ck_mqtt_on_msg'] = (b, g) => {
    if (!g._profile.isEsp32) return '';
    ensureMqtt(g);
    const topic = String(b.getFieldValue('TOPIC') || 'ck/cmd').trim() || 'ck/cmd';
    const body = g.statementToCode(b, 'DO');
    g._mqttRoutes.push({ topic, body });
    return '';
  };
  fb['ck_mqtt_payload'] = (_b, g) => {
    if (!g._profile.isEsp32) return ['String("")', ORDER.ATOMIC];
    ensureMqtt(g);
    return ['ckMqttLastPayload', ORDER.ATOMIC];
  };

  // WebServer
  fb['ck_webserver_route'] = (b, g) => {
    if (!g._profile.isEsp32) return '';
    g.addInclude('WiFi.h'); g.addInclude('WebServer.h');
    g.addGlobal('webserver_obj', 'WebServer ckWebServer(80);');
    g.addLoopAuto('webserver_loop', 'ckWebServer.handleClient();');
    const rawRoute = String(b.getFieldValue('ROUTE') || '/').trim() || '/';
    const route = rawRoute.startsWith('/') ? rawRoute : '/' + rawRoute;
    const body = g.statementToCode(b, 'DO');
    const resp = g.valueToCode(b, 'RESP', ORDER.NONE) || '"OK"';
    const idx = ++g._routeSeq;
    const fnName = `ckHandleRoute_${idx}`;
    g.addFunction(fnName, `void ${fnName}() {\n${body}  ckWebServer.send(200, "text/html; charset=utf-8", String(${resp}));\n}`);
    g._hasWebServer = true;
    g.addSetupPost(`webserver_route_${idx}`, `ckWebServer.on(${escapeCppString(route)}, ${fnName});`);
    return '';
  };
  fb['ck_webserver_arg'] = (b, g) => {
    if (!g._profile.isEsp32) return ['String("")', ORDER.ATOMIC];
    const key = g.valueToCode(b, 'KEY', ORDER.NONE) || '"val"';
    return [`ckWebServer.arg(String(${key}))`, ORDER.ATOMIC];
  };
  fb['ck_esp_free_heap'] = (_b, g) => (!g._profile.isEsp32 ? ['0', ORDER.ATOMIC] : ['(ESP.getFreeHeap() / 1024)', ORDER.ATOMIC]);
  fb['ck_esp_chip_temp'] = (_b, g) => (!g._profile.isEsp32 ? ['0.0f', ORDER.ATOMIC] : ['temperatureRead()', ORDER.ATOMIC]);
  fb['ck_esp_deep_sleep'] = (b, g) => {
    if (!g._profile.isEsp32) return '// [提示] Deep Sleep 仅支持 ESP32\n';
    const sec = g.valueToCode(b, 'SEC', ORDER.NONE) || '10';
    return `esp_sleep_enable_timer_wakeup((uint64_t)(${sec}) * 1000000ULL);\nesp_deep_sleep_start();\n`;
  };
  fb['ck_esp_restart'] = (_b, g) => (!g._profile.isEsp32 ? '' : 'ESP.restart();\n');

  // --- ESP-NOW (Universal Core 3.x / 4.x / 2.x #if guards + RTOS-safe loop dispatch) ---
  const ensureEspNow = (g) => {
    g.addInclude('WiFi.h');
    g.addInclude('esp_now.h');
    g.addInclude('esp_wifi.h');
    g.addInclude('esp_idf_version.h');
    g.addGlobal(
      'espnow_state',
      [
        'volatile bool ckEspNowHasMsg = false;',
        'volatile bool ckEspNowLastSendOk = false;',
        'char ckEspNowRxBuf[251] = {0};',
        'uint8_t ckEspNowRxMac[6] = {0};',
        'uint8_t ckEspNowChannel = 1;',
        'String ckEspNowLastMsg = "";',
        'String ckEspNowLastMac = "";',
      ].join('\n'),
    );
    g.addFunction(
      'ckEspNowCallbacks',
      [
        'bool ckEspNowParseMac(const String& s, uint8_t out[6]) {',
        '  unsigned int b[6] = {0};',
        '  if (sscanf(s.c_str(), "%x:%x:%x:%x:%x:%x", &b[0], &b[1], &b[2], &b[3], &b[4], &b[5]) != 6) return false;',
        '  for (int i = 0; i < 6; i++) out[i] = (uint8_t)b[i];',
        '  return true;',
        '}',
        '',
        'String ckEspNowFormatMac(const uint8_t mac[6]) {',
        '  char buf[18];',
        '  snprintf(buf, sizeof(buf), "%02X:%02X:%02X:%02X:%02X:%02X", mac[0], mac[1], mac[2], mac[3], mac[4], mac[5]);',
        '  return String(buf);',
        '}',
        '',
        'bool ckEspNowAddPeer(const String& macStr) {',
        '  uint8_t mac[6];',
        '  if (!ckEspNowParseMac(macStr, mac)) return false;',
        '  if (esp_now_is_peer_exist(mac)) return true;',
        '  esp_now_peer_info_t peer = {};',
        '  memcpy(peer.peer_addr, mac, 6);',
        '  peer.channel = ckEspNowChannel;',
        '  peer.encrypt = false;',
        '  return esp_now_add_peer(&peer) == ESP_OK;',
        '}',
        '',
        '#if ESP_IDF_VERSION >= ESP_IDF_VERSION_VAL(5, 5, 0)',
        'void ckOnEspNowSent(const esp_now_send_info_t *tx_info, esp_now_send_status_t status) {',
        '  (void)tx_info;',
        '#else',
        'void ckOnEspNowSent(const uint8_t *mac_addr, esp_now_send_status_t status) {',
        '  (void)mac_addr;',
        '#endif',
        '  ckEspNowLastSendOk = (status == ESP_NOW_SEND_SUCCESS);',
        '}',
        '',
        '#if ESP_IDF_VERSION >= ESP_IDF_VERSION_VAL(5, 0, 0)',
        'void ckOnEspNowRecv(const esp_now_recv_info_t *info, const uint8_t *data, int len) {',
        '  const uint8_t *srcMac = info ? info->src_addr : nullptr;',
        '#else',
        'void ckOnEspNowRecv(const uint8_t *srcMac, const uint8_t *data, int len) {',
        '#endif',
        '  int n = len > 250 ? 250 : (len < 0 ? 0 : len);',
        '  if (data && n > 0) memcpy(ckEspNowRxBuf, data, n);',
        '  ckEspNowRxBuf[n] = \'\\0\';',
        '  if (srcMac) memcpy(ckEspNowRxMac, srcMac, 6);',
        '  ckEspNowHasMsg = true;',
        '}',
        '',
        'bool ckEspNowSendText(const String& macStr, const String& msg) {',
        '  uint8_t mac[6];',
        '  if (!ckEspNowParseMac(macStr, mac)) return false;',
        '  ckEspNowAddPeer(macStr);',
        '  size_t n = msg.length() > 240 ? 240 : msg.length();',
        '  return esp_now_send(mac, (const uint8_t*)msg.c_str(), n) == ESP_OK;',
        '}',
      ].join('\n'),
    );
  };

  fb['ck_espnow_init'] = (b, g) => {
    if (!g._profile.isEsp32) return '// [提示] ESP-NOW 仅支持 ESP32 系列\n';
    ensureEspNow(g);
    const ch = parseInt(b.getFieldValue('CH') || '1', 10) || 1;
    g._hasEspNowInit = true;
    return [
      `ckEspNowChannel = ${ch};`,
      'WiFi.mode(WIFI_STA);',
      'WiFi.disconnect();',
      `esp_wifi_set_channel(${ch}, WIFI_SECOND_CHAN_NONE);`,
      'if (esp_now_init() == ESP_OK) {',
      '  esp_now_register_send_cb(ckOnEspNowSent);',
      '  esp_now_register_recv_cb(ckOnEspNowRecv);',
      '}',
      '',
    ].join('\n');
  };

  fb['ck_espnow_mac'] = (_b, g) => {
    if (!g._profile.isEsp32) return ['String("00:00:00:00:00:00")', ORDER.ATOMIC];
    g.addInclude('WiFi.h');
    g.addSetup('wifi_sta_mac', 'WiFi.mode(WIFI_STA);');
    return ['WiFi.macAddress()', ORDER.ATOMIC];
  };

  fb['ck_espnow_add_peer'] = (b, g) => {
    if (!g._profile.isEsp32) return '// [提示] ESP-NOW 仅支持 ESP32 系列\n';
    ensureEspNow(g);
    const mac = g.valueToCode(b, 'MAC', ORDER.NONE) || '"FF:FF:FF:FF:FF:FF"';
    return `ckEspNowAddPeer(String(${mac}));\n`;
  };

  fb['ck_espnow_send'] = (b, g) => {
    if (!g._profile.isEsp32) return '// [提示] ESP-NOW 仅支持 ESP32 系列\n';
    ensureEspNow(g);
    const mac = g.valueToCode(b, 'MAC', ORDER.NONE) || '"FF:FF:FF:FF:FF:FF"';
    const msg = g.valueToCode(b, 'MSG', ORDER.NONE) || '""';
    return `ckEspNowSendText(String(${mac}), String(${msg}));\n`;
  };

  fb['ck_espnow_send_ok'] = (_b, g) => {
    if (!g._profile.isEsp32) return ['false', ORDER.ATOMIC];
    ensureEspNow(g);
    return ['ckEspNowLastSendOk', ORDER.ATOMIC];
  };

  fb['ck_espnow_on_recv'] = (b, g) => {
    if (!g._profile.isEsp32) return '';
    ensureEspNow(g);
    const body = g.statementToCode(b, 'DO');
    g._espNowRecvBodies.push(body);
    return '';
  };

  fb['ck_espnow_msg'] = (_b, g) => {
    if (!g._profile.isEsp32) return ['String("")', ORDER.ATOMIC];
    ensureEspNow(g);
    return ['ckEspNowLastMsg', ORDER.ATOMIC];
  };

  fb['ck_espnow_sender_mac'] = (_b, g) => {
    if (!g._profile.isEsp32) return ['String("")', ORDER.ATOMIC];
    ensureEspNow(g);
    return ['ckEspNowLastMac', ORDER.ATOMIC];
  };
}

// ==================== Toolbox Categories & Instant Search Entries ====================
const numShadow = (val) => ({ shadow: { type: 'math_number', fields: { NUM: val } } });
const txtShadow = (val) => ({ shadow: { type: 'text', fields: { TEXT: val } } });

export function buildPeripheralCategories(p) {
  const categories = [
    {
      kind: 'category',
      name: '通信',
      colour: PERIPH_COLORS.comm,
      contents: [
        { kind: 'label', text: '── 硬件串口 (Serial) ──' },
        { kind: 'block', type: 'ck_serial_begin', fields: { BAUD: '115200' }, _kw: '串口 初始化 波特率 serial begin' },
        { kind: 'block', type: 'ck_serial_print', inputs: { TEXT: txtShadow('Hello!') }, _kw: '串口 打印 输出 println print' },
        { kind: 'block', type: 'ck_serial_write', inputs: { BYTE: numShadow(65) }, _kw: '串口 发送 字节 write' },
        { kind: 'block', type: 'ck_serial_available', _kw: '串口 可读 数据 available' },
        { kind: 'block', type: 'ck_serial_read_string', _kw: '串口 读取 文本 字符串 readString' },
        { kind: 'block', type: 'ck_serial_read_byte', _kw: '串口 读取 字节 字符 read' },
        { kind: 'block', type: 'ck_serial_parse', _kw: '串口 解析 整数 小数 parseInt parseFloat' },
        { kind: 'label', text: '── 辅助串口 / 软串口 (蓝牙/GPS) ──' },
        { kind: 'block', type: 'ck_uart2_init', fields: { RX: p.defaultMp3Rx, TX: p.defaultMp3Tx }, _kw: '软串口 蓝牙 辅助串口 UART' },
        { kind: 'block', type: 'ck_uart2_print', inputs: { TEXT: txtShadow('AT') }, _kw: '软串口 发送 蓝牙' },
        { kind: 'block', type: 'ck_uart2_available', _kw: '软串口 可读 蓝牙' },
        { kind: 'block', type: 'ck_uart2_read_string', _kw: '软串口 读取 蓝牙' },
        { kind: 'label', text: `── I2C 总线 (${p.i2cHint}) ──` },
        { kind: 'block', type: 'ck_i2c_begin', _kw: 'i2c wire 总线 初始化' },
        { kind: 'block', type: 'ck_i2c_write_reg', inputs: { ADDR: numShadow(60), REG: numShadow(0), VAL: numShadow(0) }, _kw: 'i2c 写 寄存器 wire' },
        { kind: 'block', type: 'ck_i2c_read_reg', inputs: { ADDR: numShadow(60), REG: numShadow(0) }, _kw: 'i2c 读 寄存器 wire' },
        { kind: 'label', text: '── 红外遥控 (IRremote) ──' },
        { kind: 'block', type: 'ck_ir_recv_init', fields: { PIN: p.defaultDhtPin }, _kw: '红外 遥控 接收 ir irremote' },
        { kind: 'block', type: 'ck_ir_recv_available', _kw: '红外 收到 信号 解码 decode' },
        { kind: 'block', type: 'ck_ir_recv_code', _kw: '红外 按键 编码 command' },
        { kind: 'block', type: 'ck_ir_recv_resume', _kw: '红外 继续 监听 resume' },
        { kind: 'block', type: 'ck_ir_send_nec', fields: { PIN: p.defaultServoPin }, inputs: { ADDR: numShadow(0), CMD: numShadow(1) }, _kw: '红外 发射 nec irsend' },
        { kind: 'label', text: '── JSON 数据 ──' },
        { kind: 'block', type: 'ck_json_make', inputs: { K1: txtShadow('temp'), V1: numShadow(25), K2: txtShadow('hum'), V2: numShadow(60) }, _kw: 'json 打包 生成 arduinojson' },
        { kind: 'block', type: 'ck_json_get', inputs: { JSON: txtShadow('{"temp":25}'), KEY: txtShadow('temp') }, _kw: 'json 解析 提取 字段 arduinojson' },
      ],
    },
    {
      kind: 'category',
      name: '传感器',
      colour: PERIPH_COLORS.sensor,
      contents: [
        { kind: 'label', text: '── 基础开关 / 模拟 / 超声波 ──' },
        { kind: 'block', type: 'ck_button_pressed', fields: { PIN: p.digitalPins[1]?.[1] || p.ledPin }, _kw: '按键 开关 触摸 避障 人体 pir button' },
        { kind: 'block', type: 'ck_analog_percent', fields: { PIN: p.analogPins[0]?.[1] || 'A0' }, _kw: '电位器 光敏 土壤 湿度 声音 烟雾 模拟 百分比' },
        { kind: 'block', type: 'ck_ultrasonic_cm', fields: { TRIG: p.defaultTrigPin, ECHO: p.defaultEchoPin }, _kw: '超声波 测距 距离 hcsr04 ultrasonic' },
        { kind: 'label', text: '── 温湿度 / 气象 / 光照 / 红外测温 ──' },
        { kind: 'block', type: 'ck_dht_read', fields: { MODEL: 'DHT22', PIN: p.defaultDhtPin }, _kw: '温湿度 温度 湿度 dht11 dht22' },
        { kind: 'block', type: 'ck_ds18b20_read', fields: { PIN: p.defaultDhtPin }, _kw: '温度 防水 ds18b20 onewire' },
        { kind: 'block', type: 'ck_bme280_read', _kw: '温湿度 气压 海拔 气象 bme280' },
        { kind: 'block', type: 'ck_aht20_read', _kw: '温湿度 aht10 aht20' },
        { kind: 'block', type: 'ck_bh1750_read', _kw: '光照 亮度 lux bh1750' },
        { kind: 'block', type: 'ck_mlx90614_read', _kw: '红外 测温 体温 非接触 mlx90614' },
        { kind: 'label', text: `I2C · ${p.i2cHint}` },
        ...sensors.map(s => ({ kind: 'block', type: s.type,
          _kw: [s.model, s.driver, s.header, s.label, 'I2C', ...(s.metrics || []).map(m => m[0])].join(' ') })),
        { kind: 'block', type: 'ck_kalman', inputs: { VALUE: numShadow(0) }, _kw: '卡尔曼滤波 平滑 降噪 SimpleKalmanFilter' },
        { kind: 'label', text: '── 姿态 / 激光 / 称重 / RFID / 时钟 / 颜色 ──' },
        { kind: 'block', type: 'ck_mpu6050_read', _kw: '陀螺仪 倾角 加速度 六轴 mpu6050' },
        { kind: 'block', type: 'ck_vl53l0x_read', _kw: '激光 测距 tof vl53l0x' },
        { kind: 'block', type: 'ck_hx711_init', fields: { DOUT: p.defaultTrigPin, SCK: p.defaultEchoPin }, inputs: { SCALE: numShadow(420) }, _kw: '电子秤 称重 压力 hx711' },
        { kind: 'block', type: 'ck_hx711_read', _kw: '重量 称重 hx711' },
        { kind: 'block', type: 'ck_rfid_init', fields: { SS: p.isEsp32 ? '5' : '10', RST: p.defaultDhtPin }, _kw: '刷卡 门禁 nfc rfid mfrc522' },
        { kind: 'block', type: 'ck_rfid_read_uid', _kw: '刷卡 卡号 uid rfid mfrc522' },
        { kind: 'block', type: 'ck_rtc_get', _kw: '实时时钟 时间 日期 ds3231 rtc' },
        { kind: 'block', type: 'ck_tcs34725_read', _kw: '颜色 识别 rgb tcs34725' },
      ],
    },
    {
      kind: 'category',
      name: '执行器',
      colour: PERIPH_COLORS.actuator,
      contents: [
        { kind: 'label', text: '── 舵机 & 16路舵机板 ──' },
        { kind: 'block', type: 'ck_servo_write', fields: { PIN: p.defaultServoPin }, inputs: { ANGLE: numShadow(90) }, _kw: '舵机 角度 servo' },
        { kind: 'block', type: 'ck_servo_detach', fields: { PIN: p.defaultServoPin }, _kw: '舵机 释放 detach' },
        { kind: 'block', type: 'ck_pca9685_servo', inputs: { CH: numShadow(0), ANGLE: numShadow(90) }, _kw: '舵机 16路 机械臂 pca9685 pwm' },
        { kind: 'label', text: '── 直流电机 / 智能小车 / 步进电机 ──' },
        { kind: 'block', type: 'ck_dc_motor', fields: { IN1: p.pwmPins[0]?.[1] || '5', IN2: p.pwmPins[1]?.[1] || '6' }, inputs: { SPEED: numShadow(180) }, _kw: '直流电机 马达 l298n drv8833 motor' },
        { kind: 'block', type: 'ck_car_move', fields: { L1: p.pwmPins[0]?.[1] || '5', L2: p.pwmPins[1]?.[1] || '6', R1: p.pwmPins[2]?.[1] || '9', R2: p.pwmPins[3]?.[1] || '10' }, inputs: { SPEED: numShadow(180) }, _kw: '小车 前进 后退 左转 右转 car' },
        { kind: 'block', type: 'ck_stepper_init', fields: { P1: p.digitalPins[1]?.[1] || '4', P2: p.digitalPins[2]?.[1] || '5', P3: p.digitalPins[3]?.[1] || '6', P4: p.digitalPins[4]?.[1] || '7' }, inputs: { STEPS: numShadow(2048), RPM: numShadow(10) }, _kw: '步进电机 28byj stepper' },
        { kind: 'block', type: 'ck_stepper_step', inputs: { STEPS: numShadow(512) }, _kw: '步进电机 转动 step' },
        { kind: 'label', text: '── 继电器 / 音乐 / MP3 音频 ──' },
        { kind: 'block', type: 'ck_relay_set', fields: { PIN: p.defaultDhtPin }, _kw: '继电器 开关 relay' },
        { kind: 'block', type: 'ck_buzzer_note', fields: { PIN: p.digitalPins[2]?.[1] || p.ledPin }, _kw: '蜂鸣器 音乐 音符 简谱 buzzer tone' },
        { kind: 'block', type: 'ck_dfplayer_init', fields: { RX: p.defaultMp3Rx, TX: p.defaultMp3Tx }, inputs: { VOL: numShadow(20) }, _kw: 'mp3 音频 语音 播放 dfplayer' },
        { kind: 'block', type: 'ck_dfplayer_cmd', inputs: { ARG: numShadow(1) }, _kw: 'mp3 播放 音量 下一首 dfplayer' },
      ],
    },
    {
      kind: 'category',
      name: '显示与灯效',
      colour: PERIPH_COLORS.display,
      contents: [
        { kind: 'label', text: '── WS2812 RGB 彩灯带 ──' },
        { kind: 'block', type: 'ck_neopixel_init', fields: { PIN: p.defaultRgbPin }, inputs: { COUNT: numShadow(8), BRIGHT: numShadow(50) }, _kw: '彩灯 rgb ws2812 neopixel 灯带' },
        { kind: 'block', type: 'ck_neopixel_set_preset', inputs: { IDX: numShadow(0) }, _kw: '彩灯 颜色 ws2812 neopixel' },
        { kind: 'block', type: 'ck_neopixel_set_rgb', inputs: { IDX: numShadow(0), R: numShadow(0), G: numShadow(180), B: numShadow(255) }, _kw: '彩灯 rgb 调色 ws2812' },
        { kind: 'block', type: 'ck_neopixel_hsv', inputs: { IDX: numShadow(0), HUE: numShadow(20000) }, _kw: '彩灯 彩虹 hsv 渐变 ws2812' },
        { kind: 'block', type: 'ck_neopixel_fill', _kw: '彩灯 全部 熄灭 ws2812' },
        { kind: 'block', type: 'ck_fastled_strip', fields: { PIN: p.defaultRgbPin }, inputs: { HUE: numShadow(0), BRIGHT: numShadow(32) }, _kw: 'FastLED 灯带 彩虹 WS2812B RGB 色相' },
        { kind: 'label', text: `── OLED 128×64 (${p.i2cHint}) ──` },
        { kind: 'block', type: 'ck_u8x8_line', inputs: { TEXT: txtShadow('CK Studio') }, _kw: 'U8g2 U8x8 文本 OLED SH1106 SSD1306 屏幕 显示 行' },
        { kind: 'block', type: 'ck_oled_init', _kw: 'oled 屏幕 显示 初始化 ssd1306 sh1106 Adafruit_SH110X' },
        { kind: 'block', type: 'ck_oled_clear', _kw: 'oled 清屏' },
        { kind: 'block', type: 'ck_oled_text', inputs: { X: numShadow(0), Y: numShadow(0), TEXT: txtShadow('CK Studio') }, _kw: 'oled 文字 显示 字符' },
        { kind: 'block', type: 'ck_oled_shape', inputs: { A: numShadow(10), B: numShadow(10), C: numShadow(40), D: numShadow(24) }, _kw: 'oled 画图 直线 矩形 圆' },
        { kind: 'block', type: 'ck_oled_show', _kw: 'oled 刷新 display' },
        { kind: 'label', text: '── LCD1602 / TM1637 数码管 / MAX7219 点阵 ──' },
        { kind: 'block', type: 'ck_lcd1602_init', _kw: 'lcd1602 液晶屏 i2c' },
        { kind: 'block', type: 'ck_lcd1602_print', inputs: { COL: numShadow(0), ROW: numShadow(0), TEXT: txtShadow('Hello!') }, _kw: 'lcd1602 显示' },
        { kind: 'block', type: 'ck_lcd1602_clear', _kw: 'lcd1602 清屏' },
        { kind: 'block', type: 'ck_tm1637_init', fields: { CLK: p.defaultTrigPin, DIO: p.defaultEchoPin }, _kw: '数码管 四位 tm1637' },
        { kind: 'block', type: 'ck_tm1637_show', inputs: { NUM: numShadow(1234) }, _kw: '数码管 显示 时间 tm1637' },
        { kind: 'block', type: 'ck_tm1637_clear', _kw: '数码管 清屏 tm1637' },
        { kind: 'block', type: 'ck_max7219_init', fields: { DIN: p.digitalPins[1]?.[1] || '11', CLK: p.digitalPins[2]?.[1] || '13', CS: p.digitalPins[3]?.[1] || '10' }, _kw: '点阵 8x8 led max7219' },
        { kind: 'block', type: 'ck_max7219_led', inputs: { ROW: numShadow(0), COL: numShadow(0) }, _kw: '点阵 单点 max7219' },
        { kind: 'block', type: 'ck_max7219_preset', _kw: '点阵 笑脸 爱心 图案 max7219' },
      ],
    },
    {
      kind: 'category',
      name: '存储',
      colour: PERIPH_COLORS.storage,
      contents: [
        { kind: 'label', text: p.isEsp32 ? '── NVS 闪存 (Preferences) ──' : '── EEPROM 掉电存储 ──' },
        { kind: 'block', type: 'ck_storage_write_int', inputs: { SLOT: numShadow(0), VAL: numShadow(100) }, _kw: '存储 保存 掉电' },
        { kind: 'block', type: 'ck_storage_read_int', inputs: { SLOT: numShadow(0) }, _kw: '读取 掉电' },
      ],
    },
  ];

  if (p.hasWiFi) {
    categories.push({
      kind: 'category',
      name: 'ESP32 物联网',
      colour: PERIPH_COLORS.esp32,
      contents: [
        { kind: 'label', text: '── ESP-NOW 无路由器无线通信 (Core 3.x) ──' },
        { kind: 'block', type: 'ck_espnow_init', fields: { CH: '1' }, _kw: 'espnow esp-now 无线 遥控 初始化 信道 广播' },
        { kind: 'block', type: 'ck_espnow_mac', _kw: 'espnow esp-now mac 地址 本机' },
        { kind: 'block', type: 'ck_espnow_add_peer', inputs: { MAC: txtShadow('FF:FF:FF:FF:FF:FF') }, _kw: 'espnow esp-now 配对 添加 设备 peer mac' },
        { kind: 'block', type: 'ck_espnow_send', inputs: { MAC: txtShadow('FF:FF:FF:FF:FF:FF'), MSG: txtShadow('ON') }, _kw: 'espnow esp-now 发送 广播 遥控 消息' },
        { kind: 'block', type: 'ck_espnow_send_ok', _kw: 'espnow esp-now 发送 成功 状态' },
        { kind: 'block', type: 'ck_espnow_on_recv', _kw: 'espnow esp-now 接收 收到 回调 无线' },
        { kind: 'block', type: 'ck_espnow_msg', _kw: 'espnow esp-now 收到 消息 内容 文本' },
        { kind: 'block', type: 'ck_espnow_sender_mac', _kw: 'espnow esp-now 发送方 mac 地址' },
        { kind: 'label', text: '── WiFi 联网与热点 ──' },
        { kind: 'block', type: 'ck_wifi_connect', inputs: { SSID: txtShadow('MyWiFi'), PASS: txtShadow('12345678') }, _kw: 'wifi 连接 无线 联网' },
        { kind: 'block', type: 'ck_wifi_ap', inputs: { SSID: txtShadow('CK-ESP32'), PASS: txtShadow('12345678') }, _kw: 'wifi 热点 ap' },
        { kind: 'block', type: 'ck_wifi_connected', _kw: 'wifi 状态 已连接' },
        { kind: 'block', type: 'ck_wifi_ip', _kw: 'wifi ip 地址' },
        { kind: 'block', type: 'ck_wifi_rssi', _kw: 'wifi 信号 rssi' },
        { kind: 'label', text: '── NTP 网络对时 & HTTP 接口 ──' },
        { kind: 'block', type: 'ck_ntp_sync', _kw: 'ntp 时间 同步 北京时间 时钟' },
        { kind: 'block', type: 'ck_ntp_get', _kw: 'ntp 获取 时间 日期 小时 分钟' },
        { kind: 'block', type: 'ck_http_get', inputs: { URL: txtShadow('http://httpbin.org/get') }, _kw: 'http get 请求 api 网页' },
        { kind: 'block', type: 'ck_http_post', inputs: { URL: txtShadow('http://httpbin.org/post'), BODY: txtShadow('{"ok":1}') }, _kw: 'http post 请求 json' },
        { kind: 'label', text: '── MQTT 物联网 ──' },
        { kind: 'block', type: 'ck_mqtt_connect', inputs: { HOST: txtShadow('broker.emqx.io'), PORT: numShadow(1883), CID: txtShadow('ck-esp32-01') }, _kw: 'mqtt 物联网 连接 emqx' },
        { kind: 'block', type: 'ck_mqtt_publish', inputs: { TOPIC: txtShadow('ck/sensor'), MSG: txtShadow('hello') }, _kw: 'mqtt 发布 推送 publish' },
        { kind: 'block', type: 'ck_mqtt_on_msg', _kw: 'mqtt 订阅 接收 回调 subscribe' },
        { kind: 'block', type: 'ck_mqtt_payload', _kw: 'mqtt 消息 内容 payload' },
        { kind: 'label', text: '── 局域网 WebServer & 系统 ──' },
        { kind: 'block', type: 'ck_webserver_route', fields: { ROUTE: '/' }, inputs: { RESP: txtShadow('<h1>Hello CK Studio!</h1>') }, _kw: '网页 服务器 控灯 webserver' },
        { kind: 'block', type: 'ck_webserver_arg', inputs: { KEY: txtShadow('led') }, _kw: '网页 参数 arg webserver' },
        { kind: 'block', type: 'ck_esp_free_heap', _kw: 'esp32 内存 heap' },
        { kind: 'block', type: 'ck_esp_chip_temp', _kw: 'esp32 芯片 温度' },
        { kind: 'block', type: 'ck_esp_deep_sleep', inputs: { SEC: numShadow(10) }, _kw: 'esp32 休眠 低功耗 sleep' },
        { kind: 'block', type: 'ck_esp_restart', _kw: 'esp32 重启 restart' },
      ],
    });
  }

  return categories;
}
