import { describe, it, expect } from 'vitest';
import {
  MAX_RUNTIME_SERVICE_NAME_BYTES,
  stripRuntimePIDSuffix,
  parseRuntimeServiceName,
  getUtf8ByteLength,
  buildSuggestedPublishedName,
  type ParsedServiceName,
} from '../utils/serviceName';

describe('serviceName utilities (ADR-34)', () => {
  it('defines MAX_RUNTIME_SERVICE_NAME_BYTES as 63', () => {
    expect(MAX_RUNTIME_SERVICE_NAME_BYTES).toBe(63);
  });

  const cases: Array<{ name: string; raw: string; want: ParsedServiceName }> = [
    {
      name: '现网主形态默认短名',
      raw: 'AccountService-AccountService',
      want: {
        raw: 'AccountService-AccountService',
        normalized: 'AccountService-AccountService',
        baseServiceName: 'AccountService',
        shortServiceName: 'AccountService',
        instanceName: 'AccountService',
        hasInstanceSuffix: true,
        isFullProtoFormat: false,
        isDefaultInstance: true,
      },
    },
    {
      name: '现网主形态定制短名-LocalAccountService',
      raw: 'AccountService-LocalAccountService',
      want: {
        raw: 'AccountService-LocalAccountService',
        normalized: 'AccountService-LocalAccountService',
        baseServiceName: 'AccountService',
        shortServiceName: 'AccountService',
        instanceName: 'LocalAccountService',
        hasInstanceSuffix: true,
        isFullProtoFormat: false,
        isDefaultInstance: false,
      },
    },
    {
      name: '现网主形态多实例-WeChat',
      raw: 'PaymentService-WeChat',
      want: {
        raw: 'PaymentService-WeChat',
        normalized: 'PaymentService-WeChat',
        baseServiceName: 'PaymentService',
        shortServiceName: 'PaymentService',
        instanceName: 'WeChat',
        hasInstanceSuffix: true,
        isFullProtoFormat: false,
        isDefaultInstance: false,
      },
    },
    {
      name: '现网主形态多实例-Alipay',
      raw: 'PaymentService-Alipay',
      want: {
        raw: 'PaymentService-Alipay',
        normalized: 'PaymentService-Alipay',
        baseServiceName: 'PaymentService',
        shortServiceName: 'PaymentService',
        instanceName: 'Alipay',
        hasInstanceSuffix: true,
        isFullProtoFormat: false,
        isDefaultInstance: false,
      },
    },
    {
      name: '默认实例大小写不敏感',
      raw: 'AccountService-accountservice',
      want: {
        raw: 'AccountService-accountservice',
        normalized: 'AccountService-accountservice',
        baseServiceName: 'AccountService',
        shortServiceName: 'AccountService',
        instanceName: 'accountservice',
        hasInstanceSuffix: true,
        isFullProtoFormat: false,
        isDefaultInstance: true,
      },
    },
    {
      name: '带package全限定名-WeChat',
      raw: 'demo.payment.PaymentService-WeChat',
      want: {
        raw: 'demo.payment.PaymentService-WeChat',
        normalized: 'demo.payment.PaymentService-WeChat',
        baseServiceName: 'demo.payment.PaymentService',
        shortServiceName: 'PaymentService',
        instanceName: 'WeChat',
        hasInstanceSuffix: true,
        isFullProtoFormat: true,
        isDefaultInstance: false,
      },
    },
    {
      name: '带package全限定名-LocalAccountService',
      raw: 'demo.account.AccountService-LocalAccountService',
      want: {
        raw: 'demo.account.AccountService-LocalAccountService',
        normalized: 'demo.account.AccountService-LocalAccountService',
        baseServiceName: 'demo.account.AccountService',
        shortServiceName: 'AccountService',
        instanceName: 'LocalAccountService',
        hasInstanceSuffix: true,
        isFullProtoFormat: true,
        isDefaultInstance: false,
      },
    },
    {
      name: '带package全限定名-默认实例',
      raw: 'demo.account.AccountService-AccountService',
      want: {
        raw: 'demo.account.AccountService-AccountService',
        normalized: 'demo.account.AccountService-AccountService',
        baseServiceName: 'demo.account.AccountService',
        shortServiceName: 'AccountService',
        instanceName: 'AccountService',
        hasInstanceSuffix: true,
        isFullProtoFormat: true,
        isDefaultInstance: true,
      },
    },
    {
      name: '实例名内部包含多个连字符-短名',
      raw: 'PaymentService-WeChat-CN-01',
      want: {
        raw: 'PaymentService-WeChat-CN-01',
        normalized: 'PaymentService-WeChat-CN-01',
        baseServiceName: 'PaymentService',
        shortServiceName: 'PaymentService',
        instanceName: 'WeChat-CN-01',
        hasInstanceSuffix: true,
        isFullProtoFormat: false,
        isDefaultInstance: false,
      },
    },
    {
      name: '实例名内部包含连字符-全限定名',
      raw: 'demo.payment.PaymentService-Local-01',
      want: {
        raw: 'demo.payment.PaymentService-Local-01',
        normalized: 'demo.payment.PaymentService-Local-01',
        baseServiceName: 'demo.payment.PaymentService',
        shortServiceName: 'PaymentService',
        instanceName: 'Local-01',
        hasInstanceSuffix: true,
        isFullProtoFormat: true,
        isDefaultInstance: false,
      },
    },
    {
      name: '无实例后缀裸短名',
      raw: 'AccountService',
      want: {
        raw: 'AccountService',
        normalized: 'AccountService',
        baseServiceName: 'AccountService',
        shortServiceName: 'AccountService',
        instanceName: '',
        hasInstanceSuffix: false,
        isFullProtoFormat: false,
        isDefaultInstance: false,
      },
    },
    {
      name: '无实例后缀全限定裸名',
      raw: 'demo.account.AccountService',
      want: {
        raw: 'demo.account.AccountService',
        normalized: 'demo.account.AccountService',
        baseServiceName: 'demo.account.AccountService',
        shortServiceName: 'AccountService',
        instanceName: '',
        hasInstanceSuffix: false,
        isFullProtoFormat: true,
        isDefaultInstance: false,
      },
    },
    {
      name: 'DOPRA_31B截断边界形态',
      raw: 'EquipmentDataCollectTrafficServ-EquipmentDataCollectTrafficServ',
      want: {
        raw: 'EquipmentDataCollectTrafficServ-EquipmentDataCollectTrafficServ',
        normalized: 'EquipmentDataCollectTrafficServ-EquipmentDataCollectTrafficServ',
        baseServiceName: 'EquipmentDataCollectTrafficServ',
        shortServiceName: 'EquipmentDataCollectTrafficServ',
        instanceName: 'EquipmentDataCollectTrafficServ',
        hasInstanceSuffix: true,
        isFullProtoFormat: false,
        isDefaultInstance: true,
      },
    },
    {
      name: 'PID后缀剥离-短名',
      raw: 'FooService-0-52341',
      want: {
        raw: 'FooService-0-52341',
        normalized: 'FooService-0',
        baseServiceName: 'FooService',
        shortServiceName: 'FooService',
        instanceName: '0',
        hasInstanceSuffix: true,
        isFullProtoFormat: false,
        isDefaultInstance: false,
      },
    },
    {
      name: 'PID后缀剥离-全限定名',
      raw: 'demo.foo.FooService-1-99999',
      want: {
        raw: 'demo.foo.FooService-1-99999',
        normalized: 'demo.foo.FooService-1',
        baseServiceName: 'demo.foo.FooService',
        shortServiceName: 'FooService',
        instanceName: '1',
        hasInstanceSuffix: true,
        isFullProtoFormat: true,
        isDefaultInstance: false,
      },
    },
    {
      name: '前后空白裁剪',
      raw: '  PaymentService-Alipay  ',
      want: {
        raw: '  PaymentService-Alipay  ',
        normalized: 'PaymentService-Alipay',
        baseServiceName: 'PaymentService',
        shortServiceName: 'PaymentService',
        instanceName: 'Alipay',
        hasInstanceSuffix: true,
        isFullProtoFormat: false,
        isDefaultInstance: false,
      },
    },
    {
      name: '空串返回零值',
      raw: '',
      want: {
        raw: '',
        normalized: '',
        baseServiceName: '',
        shortServiceName: '',
        instanceName: '',
        hasInstanceSuffix: false,
        isFullProtoFormat: false,
        isDefaultInstance: false,
      },
    },
    {
      name: '纯空白返回零值',
      raw: '   \t\n ',
      want: {
        raw: '',
        normalized: '',
        baseServiceName: '',
        shortServiceName: '',
        instanceName: '',
        hasInstanceSuffix: false,
        isFullProtoFormat: false,
        isDefaultInstance: false,
      },
    },
    {
      name: '异常边界-前导连字符',
      raw: '-WeChat',
      want: {
        raw: '-WeChat',
        normalized: '-WeChat',
        baseServiceName: '-WeChat',
        shortServiceName: '-WeChat',
        instanceName: '',
        hasInstanceSuffix: false,
        isFullProtoFormat: false,
        isDefaultInstance: false,
      },
    },
    {
      name: '异常边界-尾随连字符',
      raw: 'PaymentService-',
      want: {
        raw: 'PaymentService-',
        normalized: 'PaymentService-',
        baseServiceName: 'PaymentService-',
        shortServiceName: 'PaymentService-',
        instanceName: '',
        hasInstanceSuffix: false,
        isFullProtoFormat: false,
        isDefaultInstance: false,
      },
    },
    {
      name: '异常边界-单连字符',
      raw: '-',
      want: {
        raw: '-',
        normalized: '-',
        baseServiceName: '-',
        shortServiceName: '-',
        instanceName: '',
        hasInstanceSuffix: false,
        isFullProtoFormat: false,
        isDefaultInstance: false,
      },
    },
    {
      name: '异常边界-双点',
      raw: '..',
      want: {
        raw: '..',
        normalized: '..',
        baseServiceName: '..',
        shortServiceName: '..',
        instanceName: '',
        hasInstanceSuffix: false,
        isFullProtoFormat: false,
        isDefaultInstance: false,
      },
    },
    {
      name: '异常边界-前导点号',
      raw: '.AccountService-Local',
      want: {
        raw: '.AccountService-Local',
        normalized: '.AccountService-Local',
        baseServiceName: '.AccountService',
        shortServiceName: 'AccountService',
        instanceName: 'Local',
        hasInstanceSuffix: true,
        isFullProtoFormat: false,
        isDefaultInstance: false,
      },
    },
    {
      name: '异常边界-尾随点号',
      raw: 'demo.-Local',
      want: {
        raw: 'demo.-Local',
        normalized: 'demo.-Local',
        baseServiceName: 'demo.',
        shortServiceName: 'demo.',
        instanceName: 'Local',
        hasInstanceSuffix: true,
        isFullProtoFormat: false,
        isDefaultInstance: false,
      },
    },
    {
      name: '异常边界-连续双点号',
      raw: 'demo..AccountService-Local',
      want: {
        raw: 'demo..AccountService-Local',
        normalized: 'demo..AccountService-Local',
        baseServiceName: 'demo..AccountService',
        shortServiceName: 'AccountService',
        instanceName: 'Local',
        hasInstanceSuffix: true,
        isFullProtoFormat: false,
        isDefaultInstance: false,
      },
    },
    {
      name: '异常边界-包名含空格',
      raw: 'demo. AccountService-Local',
      want: {
        raw: 'demo. AccountService-Local',
        normalized: 'demo. AccountService-Local',
        baseServiceName: 'demo. AccountService',
        shortServiceName: ' AccountService',
        instanceName: 'Local',
        hasInstanceSuffix: true,
        isFullProtoFormat: false,
        isDefaultInstance: false,
      },
    },
  ];

  it.each(cases)('parseRuntimeServiceName: $name', ({ raw, want }) => {
    expect(parseRuntimeServiceName(raw)).toEqual(want);
  });

  it('verifies DOPRA 31B base length', () => {
    const parsed = parseRuntimeServiceName(
      'EquipmentDataCollectTrafficServ-EquipmentDataCollectTrafficServ'
    );
    expect(parsed.baseServiceName.length).toBe(31);
  });

  it('strips PID suffixes cleanly', () => {
    expect(stripRuntimePIDSuffix('')).toBe('');
    expect(stripRuntimePIDSuffix('   ')).toBe('');
    expect(stripRuntimePIDSuffix('FooService-0-52341')).toBe('FooService-0');
    expect(stripRuntimePIDSuffix('  demo.foo.FooService-1-99999  ')).toBe(
      'demo.foo.FooService-1'
    );
    expect(stripRuntimePIDSuffix('PaymentService-WeChat')).toBe('PaymentService-WeChat');
  });

  it('calculates UTF-8 byte lengths accurately', () => {
    expect(getUtf8ByteLength('')).toBe(0);
    expect(getUtf8ByteLength('PaymentService-WeChat')).toBe(21);
    expect(getUtf8ByteLength('a'.repeat(63))).toBe(63);
    expect(getUtf8ByteLength('服务')).toBe(6);
  });

  it('builds suggested published names using short name by default with full proto option', () => {
    expect(buildSuggestedPublishedName('demo.payment.PaymentService', 'WeChat')).toBe(
      'PaymentService-WeChat'
    );
    expect(buildSuggestedPublishedName('demo.payment.PaymentService', 'WeChat', true)).toBe(
      'demo.payment.PaymentService-WeChat'
    );
    expect(buildSuggestedPublishedName('  demo.account.AccountService  ', '  LocalAccountService  ')).toBe(
      'AccountService-LocalAccountService'
    );
    expect(buildSuggestedPublishedName('PaymentService', 'Alipay')).toBe('PaymentService-Alipay');
    expect(buildSuggestedPublishedName('demo.payment.PaymentService', '')).toBe(
      'PaymentService'
    );
    expect(buildSuggestedPublishedName('demo.payment.PaymentService', '   ', true)).toBe(
      'demo.payment.PaymentService'
    );
    expect(buildSuggestedPublishedName('', 'WeChat')).toBe('');
  });
});
