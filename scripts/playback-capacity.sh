#!/usr/bin/env bash
# Isolated encoder microbenchmark. No production mounts, tokens or networking.
# Run from the repository root. Results are not a viewer-count recommendation.
set -euo pipefail
context=${1:?usage: playback-capacity.sh DOCKER_CONTEXT [cpu|nvidia]}
device=${2:-cpu}
case "$device" in
  cpu) flags=() ;;
  nvidia) flags=(--gpus all -e NVIDIA_DRIVER_CAPABILITIES=compute,video,utility) ;;
  *) exit 64 ;;
esac
daemon=(docker --context "$context")
read -r image cpus memory <<< "$("${daemon[@]}" inspect jackui --format '{{.Image}} {{.HostConfig.NanoCpus}} {{.HostConfig.Memory}}')"
((cpus > 0 && memory > 0)) || { echo 'A bounded reference container is required.' >&2; exit 1; }
if "${daemon[@]}" top jackui -eo pid,comm | grep -qw ffmpeg; then
  echo 'Live encoder in use, defer the benchmark.' >&2
  exit 75
fi
"${daemon[@]}" run --rm --network none --read-only --tmpfs /tmp:size=192m --pids-limit 256 \
  --cpus "$(awk -v n="$cpus" 'BEGIN {print n/1e9}')" --memory "$memory" --memory-swap "$memory" \
  "${flags[@]}" --entrypoint /usr/bin/timeout -i "$image" 600 sh -s "$device" <<'BENCH'
set -eu
cd /tmp
ffmpeg -loglevel error -f lavfi -i testsrc2=size=1280x720:rate=24 -f lavfi -i sine=frequency=440 \
  -t 12 -c:v libx264 -threads 2 -preset veryfast -c:a aac -y input.mp4
read_cpu(){ awk '/usage_usec/{print $2;exit}' /sys/fs/cgroup/cpu.stat; }
read max period < /sys/fs/cgroup/cpu.max
limit=$(cat /sys/fs/cgroup/memory.max)
modes="remux audio cpu"
if [ "$1" = nvidia ]; then modes="$modes gpu"; fi
echo 'mode workers round media_seconds wall_seconds cpu_demand_percent peak_memory_percent'
for mode in $modes; do
 case "$mode" in
 remux) args='-c copy' ;;
 audio) args='-c:v copy -c:a aac' ;;
 cpu) args='-c:v libx264 -threads 2 -preset veryfast -c:a aac' ;;
 gpu) args='-c:v h264_nvenc -c:a aac' ;;
 esac
 for n in 1 2 3 4; do
  pass=1
  for r in 1 2 3; do
   before=$(read_cpu)
   start=$(cut -d' ' -f1 /proc/uptime)
   i=0
   pids=''
   while [ "$i" -lt "$n" ]; do
    ffmpeg -nostdin -loglevel error -threads 2 -i input.mp4 $args -f mpegts -y /dev/null &
    pids="$pids $!"
    i=$((i+1))
   done
   for pid in $pids; do wait "$pid" || failed=1; done
   if [ "${failed:-0}" = 1 ]; then echo "Encoder failed for $mode concurrency $n round $r" >&2; exit 1; fi
   end=$(cut -d' ' -f1 /proc/uptime)
   after=$(read_cpu)
   peak=$(cat /sys/fs/cgroup/memory.peak)
   awk -v t="$end" -v s="$start" -v delta="$((after-before))" -v q="$max" -v p="$period" -v mem="$peak" -v lim="$limit" -v m="$mode" -v n="$n" -v r="$r" 'BEGIN {
     wall=t-s; if(wall<=0) wall=0.01
     cpu=delta*p/q/120000; ram=mem/lim*100
     printf "%s %d %d 12 %.2f %.1f %.1f\n", m,n,r,wall,cpu,ram
     if (wall>12/1.1 || cpu>85 || ram>85) exit 1
   }' || pass=0
  done
  [ "$pass" = 1 ] || break
 done
done
BENCH
