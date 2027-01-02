// One descriptor drives the field choices, toolbox, module browser and C++ bindings.
const temperature = ['温度 °C', 'readTemperature()'];
const humidity = ['湿度 %', 'readHumidity()'];
export const sensors = [
  { model: 'BMP280', label: '气压与温度', icon: 'gauge', addresses: ['0x76', '0x77'],
    metrics: [temperature, ['气压 hPa', 'readPressure() / 100.0f']] },
  { model: 'SHT31', label: '温湿度', icon: 'thermometer', addresses: ['0x44', '0x45'],
    metrics: [temperature, humidity] },
  { model: 'HTU21D', label: '温湿度', icon: 'thermometer', driver: 'Adafruit_HTU21DF',
    metrics: [temperature, humidity] },
  { model: 'MCP9808', label: '高精度温度', icon: 'thermometer',
    addresses: Array.from({ length: 8 }, (_, i) => '0x' + (24 + i).toString(16).toUpperCase()),
    metrics: [['温度 °C', 'readTempC()']] },
  { model: 'INA219', label: '电压 / 电流 / 功率', icon: 'zap',
    metrics: [['总线电压 V', 'getBusVoltage_V()'], ['电流 mA', 'getCurrent_mA()'],
      ['功率 mW', 'getPower_mW()'], ['分流电压 mV', 'getShuntVoltage_mV()']] },
  { model: 'ADS1115', label: '四路 ADC 采样', icon: 'audio-waveform', header: 'Adafruit_ADS1X15',
    addresses: ['0x48', '0x49', '0x4A', '0x4B'],
    metrics: [['电压 V', 'volts'], ['原始值', 'raw']] },
  { model: 'MPR121', label: '电容触摸', icon: 'touchpad', addresses: ['0x5A', '0x5B', '0x5C', '0x5D'] },
  { model: 'ADXL345', label: '三轴加速度', icon: 'move-3d', driver: 'Adafruit_ADXL345_Unified',
    header: 'Adafruit_ADXL345_U', addresses: ['0x53', '0x1D'],
    metrics: ['x', 'y', 'z'].map(axis => [axis.toUpperCase() + ' 轴 m/s²', axis]) },
].map(s => ({ ...s, type: 'ck_' + s.model.toLowerCase() + '_read', driver: s.driver || 'Adafruit_' + s.model }));

function choices(n) {
  return Array.from({ length: n }, (_, i) => [String(i), String(i)]);
}

// All graphical drawing blocks share ckOled; U8x8 instances are per address.
export function screenConflict(blocks) {
  const graphical = new Set(), text = new Map();
  let draws = false;
  for (const b of blocks) {
    if (!b.isEnabled()) continue;
    if (b.type === 'ck_oled_init') {
      graphical.add(b.getFieldValue('DRIVER') + ':' + b.getFieldValue('ADDR'));
    } else if (b.type.startsWith('ck_oled_')) draws = true;
    if (b.type !== 'ck_u8x8_line') continue;
    const addr = b.getFieldValue('ADDR'), model = b.getFieldValue('MODEL');
    if (text.has(addr) && text.get(addr) !== model) return '同一 I2C 地址的文本屏型号不一致';
    text.set(addr, model);
  }
  if (graphical.size > 1) return '图形屏仅支持一组型号与地址，请检查 OLED 初始化积木';
  const addr = graphical.size ? [...graphical][0].split(':')[1] : draws ? '0x3C' : null;
  if (text.has(addr)) return '图形屏与文本屏不能共用同一个 I2C 地址';
  return '';
}

export function registerModules(Blockly, pinDropdown, colors) {
  const dropdown = values => new Blockly.FieldDropdown(values);
  for (const s of sensors) {
    Blockly.Blocks[s.type] = { init() {
      const line = this.appendDummyInput().appendField(s.model);
      if (s.addresses) line.appendField(dropdown(s.addresses.map(addr => [addr, addr])), 'ADDR');
      if (s.model === 'ADS1115') line.appendField('通道').appendField(dropdown(choices(4)), 'CHANNEL');
      if (s.metrics) {
        line.appendField(dropdown(s.metrics.map(([label], i) => [label, String(i)])), 'METRIC');
        this.setOutput(true, 'Number');
      } else {
        line.appendField('触点').appendField(dropdown(choices(12)), 'CHANNEL').appendField('被触摸');
        this.setOutput(true, 'Boolean');
      }
      this.setColour(colors.sensor);
      this.setTooltip(s.label + ' · I2C · ' + (s.header || s.driver) + '.h');
    } };
  }
  Blockly.Blocks.ck_kalman = { init() {
    this.appendValueInput('VALUE').setCheck('Number').appendField('卡尔曼滤波');
    this.appendDummyInput().appendField('响应').appendField(dropdown([['平衡', '0.1'], ['平稳', '0.01'], ['灵敏', '1.0']]), 'Q');
    this.setInputsInline(true);
    this.setOutput(true, 'Number');
    this.setColour(colors.sensor);
  } };
  Blockly.Blocks.ck_u8x8_line = { init() {
    const compact = globalThis.matchMedia?.('(max-width: 520px)').matches;
    const line = this.appendDummyInput().appendField('U8g2 文本屏')
      .appendField(dropdown([['SH1106', 'SH1106'], ['SSD1306', 'SSD1306']]), 'MODEL');
    (compact ? this.appendDummyInput() : line)
      .appendField(dropdown([['0x3C', '0x3C'], ['0x3D', '0x3D']]), 'ADDR')
      .appendField('行').appendField(dropdown(choices(8)), 'ROW');
    this.appendValueInput('TEXT').appendField('显示');
    this.setInputsInline(!compact);
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(colors.display);
    this.setTooltip('U8x8 · 128×64 I2C · 每行 16 个 ASCII 字符，不分配整屏缓冲区');
  } };
  Blockly.Blocks.ck_fastled_strip = { init() {
    const line = this.appendDummyInput().appendField('FastLED').appendField(pinDropdown('output'), 'PIN');
    (globalThis.matchMedia?.('(max-width: 520px)').matches ? this.appendDummyInput() : line)
      .appendField(new Blockly.FieldNumber(8, 1, 128, 1), 'COUNT').appendField('颗')
      .appendField(dropdown([['流动彩虹', 'rainbow'], ['纯色', 'solid'], ['熄灭', 'off']]), 'FX');
    this.appendValueInput('HUE').setCheck('Number').appendField('色相');
    this.appendValueInput('BRIGHT').setCheck('Number').appendField('亮度');
    this.setInputsInline(false);
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(colors.display);
    this.setTooltip('WS2812B · GRB · 色相和亮度为 0 至 255');
  } };
}

export function moduleGenerators(gen, { ORDER, resolvePinExpr, pinIdSuffix }) {
  const fb = gen.forBlock;
  for (const s of sensors) {
    fb[s.type] = (b, g) => {
      const addr = s.addresses ? b.getFieldValue('ADDR') : '';
      const obj = 'ck' + s.model + addr;
      const channel = b.getFieldValue('CHANNEL');
      const metric = s.metrics?.[Number(b.getFieldValue('METRIC'))]?.[1];
      g.addInclude('Wire.h');
      g.addInclude((s.header || s.driver) + '.h');
      g.addGlobal(obj, `${s.driver} ${obj};\nbool ${obj}Ready = false;`);
      g.addSetup(obj, `${obj}Ready = ${obj}.begin(${addr});`);
      if (s.model === 'MPR121') {
        return [`(${obj}Ready && (${obj}.touched() & (1U << ${channel})))`, ORDER.ATOMIC];
      }
      if (s.model === 'ADXL345') {
        g.addFunction(obj, `float ${obj}Read(uint8_t axis) {\n  sensors_event_t event;\n  if (!${obj}Ready || !${obj}.getEvent(&event)) return NAN;\n  return event.acceleration.v[axis];\n}`);
        return [`${obj}Read(${'xyz'.indexOf(metric)})`, ORDER.ATOMIC];
      }
      let value = `${obj}.${metric}`;
      if (s.model === 'ADS1115') {
        const raw = `${obj}.readADC_SingleEnded(${channel})`;
        value = metric === 'raw' ? raw : `${obj}.computeVolts(${raw})`;
      }
      return [`(${obj}Ready ? ${value} : NAN)`, ORDER.ATOMIC];
    };
  }
  fb.ck_kalman = (b, g) => {
    const id = 'ckKalman' + (++g._filterSeq);
    g.addInclude('SimpleKalmanFilter.h');
    g.addGlobal(id, `SimpleKalmanFilter ${id}(2, 2, ${b.getFieldValue('Q')}f);`);
    return [`${id}.updateEstimate(${g.valueToCode(b, 'VALUE', ORDER.NONE) || '0'})`, ORDER.ATOMIC];
  };
  fb.ck_u8x8_line = (b, g) => {
    const driver = b.getFieldValue('MODEL');
    const addr = b.getFieldValue('ADDR');
    const id = 'ckText' + driver + addr;
    const row = b.getFieldValue('ROW');
    const text = g.valueToCode(b, 'TEXT', ORDER.NONE) || '""';
    g.addInclude('Wire.h'); g.addInclude('U8x8lib.h');
    g.addGlobal(id, `U8X8_${driver}_128X64_NONAME_HW_I2C ${id}(U8X8_PIN_NONE);`);
    g.addSetup(id, `${id}.setI2CAddress(${addr} << 1);\n${id}.begin();\n${id}.setFont(u8x8_font_chroma48medium8_r);`);
    return `${id}.clearLine(${row});\n${id}.setCursor(0, ${row});\n${id}.print(${text});\n`;
  };
  fb.ck_fastled_strip = (b, g) => {
    const pin = resolvePinExpr(b.getFieldValue('PIN'));
    const id = 'ckStrip' + pinIdSuffix(pin);
    const count = b.getFieldValue('COUNT');
    const fx = b.getFieldValue('FX');
    const hue = g.valueToCode(b, 'HUE', ORDER.NONE) || '0';
    const brightness = g.valueToCode(b, 'BRIGHT', ORDER.NONE) || '0';
    g.addInclude('FastLED.h');
    g.addGlobal(id, `CRGB ${id}[${g._stripLengths.get(pin)}];\nCLEDController *${id}Driver;`);
    g.addSetup(id, `${id}Driver = &FastLED.addLeds<WS2812B, ${pin}, GRB>(${id}, ${g._stripLengths.get(pin)});`);
    const length = g._stripLengths.get(pin);
    const clearTail = count < length ? `fill_solid(${id} + ${count}, ${length - count}, CRGB::Black);\n  ` : '';
    const fill = fx === 'rainbow' ? `fill_rainbow(${id}, ${count}, uint8_t((${hue}) + millis() / 20), 12)`
      : `fill_solid(${id}, ${count}, ${fx === 'off' ? 'CRGB::Black' : `CHSV(${hue}, 255, 255)`})`;
    return `{\n  int ckLevel = ${brightness};\n  ${clearTail}${fill};\n  ${id}Driver->showLeds(constrain(ckLevel, 0, 255));\n}\n`;
  };
}
