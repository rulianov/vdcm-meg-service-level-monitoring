import type { TempReading, VdcmHealth } from '@/api/vdcmHealth'
import type { HealthState } from '@/domain/health'

/**
 * The CPU temperature of a vDCM: the hottest sensor of the CPU chips, which the monitor picks
 * (`temperatures.cpu`, internal/health/host.go) from the hwmon chips whose id or name says coretemp, k10temp, zenpower
 * or cpu_thermal. The hottest sensor overall (`temperatures.hottest`) may be a NIC or a power supply.
 */

/** Same marks as internal/health `cpuChipMarks`; used to pick the CPU series of the temperature trend, which carries the chip id only. */
const CPU_CHIP_MARKS = ['coretemp', 'k10temp', 'zenpower', 'cpu_thermal']

export function isCpuChip(chip: string, chipName?: string): boolean {
  return [chip, chipName ?? ''].some((text) => CPU_CHIP_MARKS.some((mark) => text.toLowerCase().includes(mark)))
}

/** Degrees below its limit at which a sensor counts as close to it. Follows internal/health/conditions.go. */
export const TEMP_MARGIN_C = 2

/** A sensor with its alarm flag set, or within `TEMP_MARGIN_C` of its critical limit. */
export function isNearLimit(r: TempReading): boolean {
  return r.critAlarm === true || (r.critCelsius !== undefined && r.celsius >= r.critCelsius - TEMP_MARGIN_C)
}

export function tempState(r: TempReading | undefined): HealthState | undefined {
  return r && isNearLimit(r) ? 'WARNING' : undefined
}

/** `Core 7 (coretemp)`; the sensor id stands in for a missing label. */
export function sensorName(r: TempReading): string {
  const name = r.label ?? `${r.chip}/${r.sensor}`
  return r.chipName ? `${name} (${r.chipName})` : name
}

export interface CpuTemperature {
  reading: TempReading
  state: HealthState | undefined
}

/** The CPU temperature of a health answer; undefined when the host is not scraped or reports no CPU sensor. */
export function cpuTemperature(health: Pick<VdcmHealth, 'host'> | undefined): CpuTemperature | undefined {
  const reading = health?.host?.temperatures.cpu
  return reading ? { reading, state: tempState(reading) } : undefined
}
