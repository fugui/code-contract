package agentproto

import "testing"

func TestParseRuntimeServiceName(t *testing.T) {
	if MaxRuntimeServiceNameBytes != 63 {
		t.Fatalf("MaxRuntimeServiceNameBytes = %d, want 63", MaxRuntimeServiceNameBytes)
	}

	cases := []struct {
		name string
		raw  string
		want ParsedServiceName
	}{
		{
			name: "现网主形态默认短名",
			raw:  "AccountService-AccountService",
			want: ParsedServiceName{
				Raw:               "AccountService-AccountService",
				Normalized:        "AccountService-AccountService",
				BaseServiceName:   "AccountService",
				ShortServiceName:  "AccountService",
				InstanceName:      "AccountService",
				HasInstanceSuffix: true,
				IsFullProtoFormat: false,
				IsDefaultInstance: true,
			},
		},
		{
			name: "现网主形态定制短名-LocalAccountService",
			raw:  "AccountService-LocalAccountService",
			want: ParsedServiceName{
				Raw:               "AccountService-LocalAccountService",
				Normalized:        "AccountService-LocalAccountService",
				BaseServiceName:   "AccountService",
				ShortServiceName:  "AccountService",
				InstanceName:      "LocalAccountService",
				HasInstanceSuffix: true,
				IsFullProtoFormat: false,
				IsDefaultInstance: false,
			},
		},
		{
			name: "现网主形态多实例-WeChat",
			raw:  "PaymentService-WeChat",
			want: ParsedServiceName{
				Raw:               "PaymentService-WeChat",
				Normalized:        "PaymentService-WeChat",
				BaseServiceName:   "PaymentService",
				ShortServiceName:  "PaymentService",
				InstanceName:      "WeChat",
				HasInstanceSuffix: true,
				IsFullProtoFormat: false,
				IsDefaultInstance: false,
			},
		},
		{
			name: "现网主形态多实例-Alipay",
			raw:  "PaymentService-Alipay",
			want: ParsedServiceName{
				Raw:               "PaymentService-Alipay",
				Normalized:        "PaymentService-Alipay",
				BaseServiceName:   "PaymentService",
				ShortServiceName:  "PaymentService",
				InstanceName:      "Alipay",
				HasInstanceSuffix: true,
				IsFullProtoFormat: false,
				IsDefaultInstance: false,
			},
		},
		{
			name: "默认实例大小写不敏感",
			raw:  "AccountService-accountservice",
			want: ParsedServiceName{
				Raw:               "AccountService-accountservice",
				Normalized:        "AccountService-accountservice",
				BaseServiceName:   "AccountService",
				ShortServiceName:  "AccountService",
				InstanceName:      "accountservice",
				HasInstanceSuffix: true,
				IsFullProtoFormat: false,
				IsDefaultInstance: true,
			},
		},
		{
			name: "带package全限定名-WeChat",
			raw:  "demo.payment.PaymentService-WeChat",
			want: ParsedServiceName{
				Raw:               "demo.payment.PaymentService-WeChat",
				Normalized:        "demo.payment.PaymentService-WeChat",
				BaseServiceName:   "demo.payment.PaymentService",
				ShortServiceName:  "PaymentService",
				InstanceName:      "WeChat",
				HasInstanceSuffix: true,
				IsFullProtoFormat: true,
				IsDefaultInstance: false,
			},
		},
		{
			name: "带package全限定名-LocalAccountService",
			raw:  "demo.account.AccountService-LocalAccountService",
			want: ParsedServiceName{
				Raw:               "demo.account.AccountService-LocalAccountService",
				Normalized:        "demo.account.AccountService-LocalAccountService",
				BaseServiceName:   "demo.account.AccountService",
				ShortServiceName:  "AccountService",
				InstanceName:      "LocalAccountService",
				HasInstanceSuffix: true,
				IsFullProtoFormat: true,
				IsDefaultInstance: false,
			},
		},
		{
			name: "带package全限定名-默认实例",
			raw:  "demo.account.AccountService-AccountService",
			want: ParsedServiceName{
				Raw:               "demo.account.AccountService-AccountService",
				Normalized:        "demo.account.AccountService-AccountService",
				BaseServiceName:   "demo.account.AccountService",
				ShortServiceName:  "AccountService",
				InstanceName:      "AccountService",
				HasInstanceSuffix: true,
				IsFullProtoFormat: true,
				IsDefaultInstance: true,
			},
		},
		{
			name: "实例名内部包含多个连字符-短名",
			raw:  "PaymentService-WeChat-CN-01",
			want: ParsedServiceName{
				Raw:               "PaymentService-WeChat-CN-01",
				Normalized:        "PaymentService-WeChat-CN-01",
				BaseServiceName:   "PaymentService",
				ShortServiceName:  "PaymentService",
				InstanceName:      "WeChat-CN-01",
				HasInstanceSuffix: true,
				IsFullProtoFormat: false,
				IsDefaultInstance: false,
			},
		},
		{
			name: "实例名内部包含连字符-全限定名",
			raw:  "demo.payment.PaymentService-Local-01",
			want: ParsedServiceName{
				Raw:               "demo.payment.PaymentService-Local-01",
				Normalized:        "demo.payment.PaymentService-Local-01",
				BaseServiceName:   "demo.payment.PaymentService",
				ShortServiceName:  "PaymentService",
				InstanceName:      "Local-01",
				HasInstanceSuffix: true,
				IsFullProtoFormat: true,
				IsDefaultInstance: false,
			},
		},
		{
			name: "无实例后缀裸短名",
			raw:  "AccountService",
			want: ParsedServiceName{
				Raw:               "AccountService",
				Normalized:        "AccountService",
				BaseServiceName:   "AccountService",
				ShortServiceName:  "AccountService",
				InstanceName:      "",
				HasInstanceSuffix: false,
				IsFullProtoFormat: false,
				IsDefaultInstance: false,
			},
		},
		{
			name: "无实例后缀全限定裸名",
			raw:  "demo.account.AccountService",
			want: ParsedServiceName{
				Raw:               "demo.account.AccountService",
				Normalized:        "demo.account.AccountService",
				BaseServiceName:   "demo.account.AccountService",
				ShortServiceName:  "AccountService",
				InstanceName:      "",
				HasInstanceSuffix: false,
				IsFullProtoFormat: true,
				IsDefaultInstance: false,
			},
		},
		{
			name: "DOPRA_31B截断边界形态",
			raw:  "EquipmentDataCollectTrafficServ-EquipmentDataCollectTrafficServ",
			want: ParsedServiceName{
				Raw:               "EquipmentDataCollectTrafficServ-EquipmentDataCollectTrafficServ",
				Normalized:        "EquipmentDataCollectTrafficServ-EquipmentDataCollectTrafficServ",
				BaseServiceName:   "EquipmentDataCollectTrafficServ",
				ShortServiceName:  "EquipmentDataCollectTrafficServ",
				InstanceName:      "EquipmentDataCollectTrafficServ",
				HasInstanceSuffix: true,
				IsFullProtoFormat: false,
				IsDefaultInstance: true,
			},
		},
		{
			name: "PID后缀剥离-短名",
			raw:  "FooService-0-52341",
			want: ParsedServiceName{
				Raw:               "FooService-0-52341",
				Normalized:        "FooService-0",
				BaseServiceName:   "FooService",
				ShortServiceName:  "FooService",
				InstanceName:      "0",
				HasInstanceSuffix: true,
				IsFullProtoFormat: false,
				IsDefaultInstance: false,
			},
		},
		{
			name: "PID后缀剥离-全限定名",
			raw:  "demo.foo.FooService-1-99999",
			want: ParsedServiceName{
				Raw:               "demo.foo.FooService-1-99999",
				Normalized:        "demo.foo.FooService-1",
				BaseServiceName:   "demo.foo.FooService",
				ShortServiceName:  "FooService",
				InstanceName:      "1",
				HasInstanceSuffix: true,
				IsFullProtoFormat: true,
				IsDefaultInstance: false,
			},
		},
		{
			name: "前后空白裁剪",
			raw:  "  PaymentService-Alipay  ",
			want: ParsedServiceName{
				Raw:               "  PaymentService-Alipay  ",
				Normalized:        "PaymentService-Alipay",
				BaseServiceName:   "PaymentService",
				ShortServiceName:  "PaymentService",
				InstanceName:      "Alipay",
				HasInstanceSuffix: true,
				IsFullProtoFormat: false,
				IsDefaultInstance: false,
			},
		},
		{
			name: "空串返回零值",
			raw:  "",
			want: ParsedServiceName{},
		},
		{
			name: "纯空白返回零值",
			raw:  "   \t\n ",
			want: ParsedServiceName{},
		},
		{
			name: "异常边界-前导连字符",
			raw:  "-WeChat",
			want: ParsedServiceName{
				Raw:               "-WeChat",
				Normalized:        "-WeChat",
				BaseServiceName:   "-WeChat",
				ShortServiceName:  "-WeChat",
				InstanceName:      "",
				HasInstanceSuffix: false,
				IsFullProtoFormat: false,
				IsDefaultInstance: false,
			},
		},
		{
			name: "异常边界-尾随连字符",
			raw:  "PaymentService-",
			want: ParsedServiceName{
				Raw:               "PaymentService-",
				Normalized:        "PaymentService-",
				BaseServiceName:   "PaymentService-",
				ShortServiceName:  "PaymentService-",
				InstanceName:      "",
				HasInstanceSuffix: false,
				IsFullProtoFormat: false,
				IsDefaultInstance: false,
			},
		},
		{
			name: "异常边界-单连字符",
			raw:  "-",
			want: ParsedServiceName{
				Raw:               "-",
				Normalized:        "-",
				BaseServiceName:   "-",
				ShortServiceName:  "-",
				InstanceName:      "",
				HasInstanceSuffix: false,
				IsFullProtoFormat: false,
				IsDefaultInstance: false,
			},
		},
		{
			name: "异常边界-双点",
			raw:  "..",
			want: ParsedServiceName{
				Raw:               "..",
				Normalized:        "..",
				BaseServiceName:   "..",
				ShortServiceName:  "..",
				InstanceName:      "",
				HasInstanceSuffix: false,
				IsFullProtoFormat: false,
				IsDefaultInstance: false,
			},
		},
		{
			name: "异常边界-前导点号",
			raw:  ".AccountService-Local",
			want: ParsedServiceName{
				Raw:               ".AccountService-Local",
				Normalized:        ".AccountService-Local",
				BaseServiceName:   ".AccountService",
				ShortServiceName:  "AccountService",
				InstanceName:      "Local",
				HasInstanceSuffix: true,
				IsFullProtoFormat: false,
				IsDefaultInstance: false,
			},
		},
		{
			name: "异常边界-尾随点号",
			raw:  "demo.-Local",
			want: ParsedServiceName{
				Raw:               "demo.-Local",
				Normalized:        "demo.-Local",
				BaseServiceName:   "demo.",
				ShortServiceName:  "demo.",
				InstanceName:      "Local",
				HasInstanceSuffix: true,
				IsFullProtoFormat: false,
				IsDefaultInstance: false,
			},
		},
		{
			name: "异常边界-连续双点号",
			raw:  "demo..AccountService-Local",
			want: ParsedServiceName{
				Raw:               "demo..AccountService-Local",
				Normalized:        "demo..AccountService-Local",
				BaseServiceName:   "demo..AccountService",
				ShortServiceName:  "AccountService",
				InstanceName:      "Local",
				HasInstanceSuffix: true,
				IsFullProtoFormat: false,
				IsDefaultInstance: false,
			},
		},
		{
			name: "异常边界-包名含空格",
			raw:  "demo. AccountService-Local",
			want: ParsedServiceName{
				Raw:               "demo. AccountService-Local",
				Normalized:        "demo. AccountService-Local",
				BaseServiceName:   "demo. AccountService",
				ShortServiceName:  " AccountService",
				InstanceName:      "Local",
				HasInstanceSuffix: true,
				IsFullProtoFormat: false,
				IsDefaultInstance: false,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseRuntimeServiceName(tc.raw)
			if got != tc.want {
				t.Fatalf("ParseRuntimeServiceName(%q) =\n  %+v\nwant:\n  %+v", tc.raw, got, tc.want)
			}
		})
	}

	// 验证 DOPRA 31B 截断长度断言
	dopra := ParseRuntimeServiceName("EquipmentDataCollectTrafficServ-EquipmentDataCollectTrafficServ")
	if len(dopra.BaseServiceName) != 31 {
		t.Fatalf("len(dopra.BaseServiceName) = %d, want 31", len(dopra.BaseServiceName))
	}
}

func TestStripRuntimePIDSuffix(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"FooService-0-52341", "FooService-0"},
		{"  demo.foo.FooService-1-99999  ", "demo.foo.FooService-1"},
		{"PaymentService-WeChat", "PaymentService-WeChat"},
		{"AccountService-123", "AccountService-123"},
	}
	for _, tc := range cases {
		if got := StripRuntimePIDSuffix(tc.raw); got != tc.want {
			t.Errorf("StripRuntimePIDSuffix(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}
