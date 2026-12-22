package ebpf

//go:generate go run github.com/cilium/ebpf/cmd/bpf2go -target bpfel,bpfeb -type pubsub_target_proc -type pubsub_topic_key -type pubsub_rate_config -type pubsub_rate_state -type pubsub_uprobe_event pubsub_probe bpf/pubsub_probe.c -- -I/usr/include -I/usr/include/x86_64-linux-gnu
