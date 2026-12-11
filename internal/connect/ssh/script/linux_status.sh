#!/usr/bin/env bash
set -euo pipefail
export LC_ALL=C LANG=C

CPU_INTERVAL="${CPU_INTERVAL:-1}"
NET_INTERVAL="${NET_INTERVAL:-3}"
DISK_IO_INTERVAL="${DISK_IO_INTERVAL:-1.0}"
SECTOR_SIZE="${SECTOR_SIZE:-512}"
DISK_SPACE_TIMEOUT="${DISK_SPACE_TIMEOUT:-10}"
PROC_NET_TCP_FILES="${PROC_NET_TCP_FILES:-/proc/net/tcp /proc/net/tcp6}"
PROC_NET_UDP_FILES="${PROC_NET_UDP_FILES:-/proc/net/udp /proc/net/udp6}"
PROC_STAT_FILE="${PROC_STAT_FILE:-/proc/stat}"
PROC_CPUINFO_FILE="${PROC_CPUINFO_FILE:-/proc/cpuinfo}"
SYS_HYPERVISOR_TYPE_FILE="${SYS_HYPERVISOR_TYPE_FILE:-/sys/hypervisor/type}"
PROC_XEN_DIR="${PROC_XEN_DIR:-/proc/xen}"
PROC_XEN_CAPABILITIES_FILE="${PROC_XEN_CAPABILITIES_FILE:-/proc/xen/capabilities}"
SYS_DMI_ID_DIR="${SYS_DMI_ID_DIR:-/sys/class/dmi/id}"
DEVICE_TREE_DIRS="${DEVICE_TREE_DIRS:-/proc/device-tree /sys/firmware/devicetree/base}"

case "$DISK_SPACE_TIMEOUT" in
  ''|*[!0-9]*) DISK_SPACE_TIMEOUT=10 ;;
esac
if (( DISK_SPACE_TIMEOUT <= 0 )); then
  DISK_SPACE_TIMEOUT=10
fi

if [ -d /dev/shm ] && mkdir -p /dev/shm 2>/dev/null; then
  tmpdir="$(mktemp -d -p /dev/shm)"
else
  tmpdir="$(mktemp -d)"
fi
pid_dspace=""
dspace_failure_noticed=0
cleanup() {
  local status=$?
  trap - EXIT
  if [ -n "${pid_dspace:-}" ] && kill -0 "$pid_dspace" 2>/dev/null; then
    kill "$pid_dspace" 2>/dev/null || true
  fi
  rm -rf "$tmpdir"
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# Virtualization detection (physical machines omit cpu_steal)
cpuinfo_has_hypervisor_flag() {
  [ -r "$PROC_CPUINFO_FILE" ] || return 1
  awk -F: '
    {
      k = tolower($1)
      gsub(/^[[:space:]]+|[[:space:]]+$/, "", k)
      if (k != "flags" && k != "features") next
      val = tolower(substr($0, index($0, ":") + 1))
      n = split(val, parts, /[[:space:]]+/)
      for (i = 1; i <= n; i++) {
        if (parts[i] == "hypervisor") { found = 1; exit 0 }
      }
    }
    END { exit(found ? 0 : 1) }
  ' "$PROC_CPUINFO_FILE" 2>/dev/null
}

cpuinfo_indicates_vm() {
  [ -r "$PROC_CPUINFO_FILE" ] || return 1
  awk -F: '
    {
      k = tolower($1)
      gsub(/^[[:space:]]+|[[:space:]]+$/, "", k)
      val = tolower(substr($0, index($0, ":") + 1))
      if (k == "flags" || k == "features") {
        n = split(val, parts, /[[:space:]]+/)
        for (i = 1; i <= n; i++) {
          if (parts[i] == "hypervisor") { found = 1; exit 0 }
        }
      } else if (k == "model name" || k == "vendor_id") {
        if (index(val, "qemu virtual cpu") ||
            index(val, "common kvm processor") ||
            index(val, "common 32-bit kvm processor") ||
            index(val, "kvmkvmkvm") ||
            index(val, "vmwarevmware") ||
            index(val, "xenvmmxenvmm") ||
            index(val, "microsoft hv") ||
            index(val, "bhyve bhyve")) {
          found = 1
          exit 0
        }
      }
    }
    END { exit(found ? 0 : 1) }
  ' "$PROC_CPUINFO_FILE" 2>/dev/null
}

is_xen_dom0() {
  [ -r "$PROC_XEN_CAPABILITIES_FILE" ] || return 1
  grep -qi 'control_d' "$PROC_XEN_CAPABILITIES_FILE" 2>/dev/null
}

xen_or_hypervisor_guest() {
  local htype=""
  if [ -r "$SYS_HYPERVISOR_TYPE_FILE" ]; then
    htype=$(tr -d '[:space:]' < "$SYS_HYPERVISOR_TYPE_FILE" 2>/dev/null || true)
    if [ -n "$htype" ]; then
      if is_xen_dom0; then
        return 1
      fi
      return 0
    fi
  fi
  if [ -d "$PROC_XEN_DIR" ]; then
    if is_xen_dom0; then
      return 1
    fi
    return 0
  fi
  return 1
}

dmi_indicates_vm() {
  [ -d "$SYS_DMI_ID_DIR" ] || return 1
  if [ -r "$SYS_DMI_ID_DIR/product_name" ]; then
    if grep -qi '\.metal' "$SYS_DMI_ID_DIR/product_name" 2>/dev/null; then
      return 1
    fi
  fi
  local name file val
  for name in sys_vendor product_name board_vendor bios_vendor chassis_vendor product_version; do
    file="$SYS_DMI_ID_DIR/$name"
    [ -r "$file" ] || continue
    val=$(tr '[:upper:]' '[:lower:]' < "$file" 2>/dev/null || true)
    case "$val" in
      *qemu*|*kvm*|*bochs*|*vmware*|*virtualbox*|*innotek*|*xen*|*parallels*|*bhyve*|*"virtual machine"*|*hyper-v*|*openstack*|*kubevirt*|*"amazon ec2"*|*"google compute engine"*|*"alibaba cloud ecs"*|*"tencent cloud cvm"*|*digitalocean*|*"standard pc (i440fx"*|*"standard pc (q35"*|*"cloud hypervisor"*|*firecracker*|*"apple virtualization"*|*vserver*)
        return 0
        ;;
    esac
  done
  return 1
}

device_tree_indicates_vm() {
  local dir val
  for dir in $DEVICE_TREE_DIRS; do
    if [ -r "$dir/hypervisor/compatible" ]; then
      val=$(tr '\000' ' ' < "$dir/hypervisor/compatible" 2>/dev/null | tr -d '[:space:]' || true)
      if [ -n "$val" ]; then
        return 0
      fi
    fi
    if [ -r "$dir/compatible" ]; then
      val=$(tr '\000' ' ' < "$dir/compatible" 2>/dev/null | tr '[:upper:]' '[:lower:]' || true)
      case "$val" in
        *"linux,dummy-virt"*|*qemu*|*vmware*|*xen*|*"apple,virtual-machine"*)
          return 0
          ;;
      esac
    fi
  done
  return 1
}

detect_virtual_machine() {
  if command -v systemd-detect-virt >/dev/null 2>&1; then
    local virt_out=""
    local virt_rc=0
    virt_out=$(systemd-detect-virt --vm 2>/dev/null) || virt_rc=$?
    virt_out=$(printf '%s' "$virt_out" | tr '[:upper:]' '[:lower:]' | tr -d '[:space:]')
    if [ "$virt_rc" -eq 0 ] && [ -n "$virt_out" ] && [ "$virt_out" != "none" ]; then
      return 0
    fi
    if [ "$virt_out" = "none" ]; then
      if cpuinfo_has_hypervisor_flag || device_tree_indicates_vm; then
        return 0
      fi
      return 1
    fi
  fi

  if cpuinfo_indicates_vm; then
    return 0
  fi
  if xen_or_hypervisor_guest; then
    return 0
  fi
  if dmi_indicates_vm; then
    return 0
  fi
  if device_tree_indicates_vm; then
    return 0
  fi
  return 1
}

# CPU task
cpu_task() {
  local out="$1"
  local u1=0 n1=0 s1=0 id1=0 iw1=0 ir1=0 si1=0 st1=0
  local u2=0 n2=0 s2=0 id2=0 iw2=0 ir2=0 si2=0 st2=0
  read -r _ u1 n1 s1 id1 iw1 ir1 si1 st1 _ < "$PROC_STAT_FILE"
  u1=${u1:-0}; n1=${n1:-0}; s1=${s1:-0}; id1=${id1:-0}
  iw1=${iw1:-0}; ir1=${ir1:-0}; si1=${si1:-0}; st1=${st1:-0}
  total1=$((u1 + n1 + s1 + id1 + iw1 + ir1 + si1 + st1))
  idle1=$((id1 + iw1))
  sleep "$CPU_INTERVAL"
  read -r _ u2 n2 s2 id2 iw2 ir2 si2 st2 _ < "$PROC_STAT_FILE"
  u2=${u2:-0}; n2=${n2:-0}; s2=${s2:-0}; id2=${id2:-0}
  iw2=${iw2:-0}; ir2=${ir2:-0}; si2=${si2:-0}; st2=${st2:-0}
  total2=$((u2 + n2 + s2 + id2 + iw2 + ir2 + si2 + st2))
  idle2=$((id2 + iw2))
  td=$((total2 - total1))
  idd=$((idle2 - idle1))
  std=$((st2 - st1))
  if (( std < 0 )); then
    std=0
  fi
  if (( td <= 0 )); then
    printf "cpu=0.00\n"
    if [ "${REPORT_CPU_STEAL:-0}" = "1" ]; then
      printf "cpu_steal=0.00\n"
    fi
  else
    awk -v id="$idd" -v td="$td" -v st="$std" -v report_steal="${REPORT_CPU_STEAL:-0}" 'BEGIN{
      cpu = (1 - id/td)*100
      if (cpu < 0) cpu = 0
      if (cpu > 100) cpu = 100
      printf "cpu=%.2f\n", cpu
      if (report_steal == 1) {
        steal = (st/td)*100
        if (steal < 0) steal = 0
        if (steal > 100) steal = 100
        printf "cpu_steal=%.2f\n", steal
      }
    }'
  fi > "$out"
}

# MEM task
mem_task() {
  local out="$1"
  awk '
    /^MemTotal:/     {t=$2}
    /^MemAvailable:/ {a=$2}
    /^SwapTotal:/    {st=$2}
    /^SwapFree:/     {sf=$2}
    END {
      if (t=="") t=0;
      if (a=="") a=0;
      if (st=="") st=0;
      if (sf=="") sf=0;
      used = t - a;
      swap_used = st - sf;
      printf "mem_total_mb=%.2f\nmem_used_mb=%.2f\nswap_total_mb=%.2f\nswap_used_mb=%.2f\n", t/1024.0, used/1024.0, st/1024.0, swap_used/1024.0
    }' /proc/meminfo > "$out"
}

# Disk space task (multi-disk)
run_disk_df() {
  if command -v timeout >/dev/null 2>&1; then
    timeout "$DISK_SPACE_TIMEOUT" df -P -B1 -x tmpfs -x devtmpfs -x squashfs -x overlay -x iso9660 -x efivarfs -x autofs
  else
    df -P -B1 -x tmpfs -x devtmpfs -x squashfs -x overlay -x iso9660 -x efivarfs -x autofs
  fi
}

json_escape() {
  local value="$1"
  value=${value//\\/\\\\}
  value=${value//\"/\\\"}
  value=${value//$'\t'/\\t}
  value=${value//$'\r'/\\r}
  value=${value//$'\n'/\\n}
  printf '%s' "$value"
}

disk_space_task() {
  local out="$1"
  local next="${out}.next.${BASHPID}"
  local raw="${out}.df.${BASHPID}"
  local records="${out}.records.${BASHPID}"
  local min_size_bytes=$((5 * 1024 * 1024 * 1024))
  local first=1
  local df_status=0
  local total_gb used_gb mp escaped_mp

  if run_disk_df > "$raw" 2>/dev/null; then
    df_status=0
  else
    df_status=$?
  fi

  if ! awk -v min="$min_size_bytes" '
        NR > 1 && NF >= 6 && $2 ~ /^[0-9]+$/ && $3 ~ /^[0-9]+$/ {
          total = $2
          used = $3
          mp = $6
          for (i = 7; i <= NF; i++) mp = mp " " $i
          if (mp ~ /^\/(boot|snap\/|sys|proc|dev|run)/) next
          if (mp != "/" && total < min) next
          printf "%.2f\t%.2f\t%s\n", total/1024/1024/1024, used/1024/1024/1024, mp
        }' "$raw" > "$records"; then
    rm -f "$next" "$raw" "$records"
    return 1
  fi

  if { [ "$df_status" -ne 0 ] && [ ! -s "$records" ]; } \
    || [ "$df_status" -eq 124 ] || [ "$df_status" -eq 137 ]; then
    rm -f "$next" "$raw" "$records"
    return 1
  fi

  printf 'disks=[' > "$next"
  while IFS=$'\t' read -r total_gb used_gb mp; do
    escaped_mp=$(json_escape "$mp")
    if [ "$first" -eq 1 ]; then
      first=0
    else
      printf ',' >> "$next"
    fi
    printf '{"mp":"%s","total_gb":%s,"used_gb":%s}' "$escaped_mp" "$total_gb" "$used_gb" >> "$next"
  done < "$records"

  if ! printf ']\n' >> "$next" || ! mv -f "$next" "$out"; then
    rm -f "$next" "$raw" "$records"
    return 1
  fi
  rm -f "$raw" "$records"
}

refresh_disk_space_task() {
  local out="$1"
  local done="${out}.done"

  if [ -n "$pid_dspace" ]; then
    if [ ! -f "$done" ]; then
      return 0
    fi
    if ! wait "$pid_dspace"; then
      if [ "$dspace_failure_noticed" -eq 0 ]; then
        printf '%s\n' "disk_space_task: collection failed; preserving the previous disk sample" >&2
        dspace_failure_noticed=1
      fi
    else
      dspace_failure_noticed=0
    fi
    rm -f "$done"
    pid_dspace=""
  fi

  rm -f "$done"
  (
    status=0
    disk_space_task "$out" || status=$?
    printf '%d\n' "$status" > "$done"
    exit "$status"
  ) &
  pid_dspace=$!
}

# NET task
net_task() {
  local out="${1:-}"
  if [ -z "${out}" ]; then
    printf '%s\n' "net_task: missing output file argument" >&2
    return 1
  fi

  local r1 t1 r2 t2

  read -r r1 t1 < <(awk 'NR>2 && $1 !~ /^(lo|veth|docker|br-):/ {rx += $2; tx += $10} END {printf "%.0f %.0f\n", rx, tx}' /proc/net/dev)

  sleep "$NET_INTERVAL"

  read -r r2 t2 < <(awk 'NR>2 && $1 !~ /^(lo|veth|docker|br-):/ {rx += $2; tx += $10} END {printf "%.0f %.0f\n", rx, tx}' /proc/net/dev)

  local rx_delta tx_delta
  rx_delta=$((r2 - r1))
  tx_delta=$((t2 - t1))

  if (( rx_delta < 0 )); then
    rx_delta=$((r2 + 4294967296 - r1))
  fi
  if (( tx_delta < 0 )); then
    tx_delta=$((t2 + 4294967296 - t1))
  fi
  if (( rx_delta < 0 )); then rx_delta=0; fi
  if (( tx_delta < 0 )); then tx_delta=0; fi

  awk -v rxd="$rx_delta" -v txd="$tx_delta" -v r2="$r2" -v t2="$t2" -v s="$NET_INTERVAL" 'BEGIN{
    printf "rx_kib_s=%.2f\n", rxd/1024.0/s;
    printf "tx_kib_s=%.2f\n", txd/1024.0/s;
    printf "rx_total_mb=%.2f\n", r2/1024/1024;
    printf "tx_total_mb=%.2f\n", t2/1024/1024;
  }' > "$out"
}

# Disk IO task
disk_io_task() {
  local out="$1"
  local sample="$DISK_IO_INTERVAL"
  read -r rsec1 wsec1 rops1 wops1 < <(
    awk '{
      dev=$3
      if (dev ~ /^(ram|loop|fd)/) next
      rsec += $6
      wsec += $10
      rops += $4
      wops += $8
    }
    END {printf "%.0f %.0f %.0f %.0f\n", rsec+0, wsec+0, rops+0, wops+0}' /proc/diskstats)
  sleep "$sample"
  read -r rsec2 wsec2 rops2 wops2 < <(
    awk '{
      dev=$3
      if (dev ~ /^(ram|loop|fd)/) next
      rsec += $6
      wsec += $10
      rops += $4
      wops += $8
    }
    END {printf "%.0f %.0f %.0f %.0f\n", rsec+0, wsec+0, rops+0, wops+0}' /proc/diskstats)
  rsec_delta=$((rsec2 - rsec1))
  wsec_delta=$((wsec2 - wsec1))
  rops_delta=$((rops2 - rops1))
  wops_delta=$((wops2 - wops1))
  rbytes=$((rsec_delta * SECTOR_SIZE))
  wbytes=$((wsec_delta * SECTOR_SIZE))
  awk -v rb="$rbytes" -v wb="$wbytes" -v s="$sample" -v ro="$rops_delta" -v wo="$wops_delta" \
    'BEGIN {
      if (s<=0) s=1;
      printf "disk_read_kib_s=%.2f\n", rb/s/1024.0;
      printf "disk_write_kib_s=%.2f\n", wb/s/1024.0;
      printf "disk_read_iops=%.2f\n", ro/s;
      printf "disk_write_iops=%.2f\n", wo/s;
    }' > "$out"
}

# TCP/UDP connections task
tcp_udp_task() {
  local out="$1"
  local tcp_total=0
  local udp_total=0
  local file count

  for file in $PROC_NET_TCP_FILES; do
    if [ -r "$file" ]; then
      count=$(awk 'END { print (NR > 1) ? NR - 1 : 0 }' "$file" 2>/dev/null) || count=0
      tcp_total=$((tcp_total + count))
    fi
  done

  for file in $PROC_NET_UDP_FILES; do
    if [ -r "$file" ]; then
      count=$(awk 'END { print (NR > 1) ? NR - 1 : 0 }' "$file" 2>/dev/null) || count=0
      udp_total=$((udp_total + count))
    fi
  done

  {
    printf "tcp_total=%d\n" "$tcp_total"
    printf "udp_total=%d\n" "$udp_total"
  } > "$out"
}

cpu_f="$tmpdir/cpu"
mem_f="$tmpdir/mem"
disk_space_f="$tmpdir/dspace"
net_f="$tmpdir/net"
diskio_f="$tmpdir/dio"
tcp_udp_f="$tmpdir/tcpudp"

printf 'disks=[]\n' > "$disk_space_f"
if [ -z "${REPORT_CPU_STEAL+x}" ]; then
  if detect_virtual_machine; then
    REPORT_CPU_STEAL=1
  else
    REPORT_CPU_STEAL=0
  fi
fi

while true; do
  : > "$cpu_f" "$mem_f" "$net_f" "$diskio_f" "$tcp_udp_f"

  cpu_task "$cpu_f" & pid_cpu=$!
  mem_task "$mem_f" & pid_mem=$!
  refresh_disk_space_task "$disk_space_f"
  net_task "$net_f" & pid_net=$!
  disk_io_task "$diskio_f" & pid_dio=$!
  tcp_udp_task "$tcp_udp_f" & pid_tcpudp=$!

  wait "$pid_cpu" || true
  wait "$pid_mem" || true
  wait "$pid_net" || true
  wait "$pid_dio" || true
  wait "$pid_tcpudp" || true

  for result_f in "$cpu_f" "$mem_f" "$disk_space_f" "$net_f" "$diskio_f" "$tcp_udp_f"; do
    cat "$result_f"
    printf '\n'
  done | awk '
    BEGIN { printf "{"; first=1 }
    /^[[:space:]]*$/ { next }
    {
      gsub(/^[[:space:]]+|[[:space:]]+$/,"")
      idx = index($0, "=")
      if (idx == 0) next
      k = substr($0, 1, idx-1)
      v = substr($0, idx+1)
      if (!first) printf ", "; first=0
      if (substr(v, 1, 1) == "[") {
        printf "\"%s\": %s", k, v
      } else {
        printf "\"%s\": %s", k, v
      }
    }
    END { print "}" }'

  sleep 0.1
done
