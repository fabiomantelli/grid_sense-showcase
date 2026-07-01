use rand::Rng;
use rand::rngs::SmallRng;

/// An oscillatory mode superimposed on 60 Hz nominal frequency.
pub struct Mode {
    /// Modal frequency in Hz (0.1–2.0 Hz inter-area range)
    pub freq: f64,
    /// Amplitude in Hz
    pub amplitude: f64,
    /// Damping ratio (positive = stable)
    pub zeta: f64,
    /// Phase offset in radians
    pub phase: f64,
}

/// Transient fault state: step deviation decaying over time.
pub struct Fault {
    pub start_t: f64,
    pub magnitude: f64,
    pub decay_tau: f64,
}

impl Fault {
    pub fn value_at(&self, t: f64) -> f64 {
        let dt = t - self.start_t;
        if dt < 0.0 {
            return 0.0;
        }
        self.magnitude * (-dt / self.decay_tau).exp()
    }

    pub fn is_expired(&self, t: f64) -> bool {
        (t - self.start_t) > 5.0 * self.decay_tau
    }
}

/// Generates continuous PMU-like frequency signal.
pub struct SignalGenerator {
    modes: Vec<Mode>,
    noise_sigma: f64,
    pub active_fault: Option<Fault>,
    fault_prob_per_sample: f64,
    rng: SmallRng,
}

impl SignalGenerator {
    pub fn new(rng: SmallRng, fault_prob_per_sample: f64) -> Self {
        let mut gen = Self {
            modes: Vec::new(),
            noise_sigma: 0.002,
            active_fault: None,
            fault_prob_per_sample,
            rng,
        };
        gen.randomize_modes();
        gen
    }

    fn randomize_modes(&mut self) {
        // 2–3 inter-area modes per site, each with random parameters
        let n_modes = self.rng.gen_range(2..=3_usize);
        self.modes = (0..n_modes)
            .map(|_| Mode {
                freq: self.rng.gen_range(0.15..1.8_f64),
                amplitude: self.rng.gen_range(0.005..0.04_f64),
                zeta: self.rng.gen_range(0.03..0.12_f64),
                phase: self.rng.gen_range(0.0..std::f64::consts::TAU),
            })
            .collect();
    }

    /// Sample frequency at time `t` (seconds since start).
    pub fn sample_freq(&mut self, t: f64) -> f64 {
        // Possibly inject a fault
        if self.active_fault.as_ref().map_or(true, |f| f.is_expired(t)) {
            self.active_fault = None;
            if self.rng.gen::<f64>() < self.fault_prob_per_sample {
                let magnitude = self.rng.gen_range(-0.25..0.25_f64);
                self.active_fault = Some(Fault {
                    start_t: t,
                    magnitude,
                    decay_tau: self.rng.gen_range(3.0..10.0),
                });
            }
        }

        let fault_contrib = self
            .active_fault
            .as_ref()
            .map_or(0.0, |f| f.value_at(t));

        let modal_contrib: f64 = self.modes.iter().map(|m| {
            let omega = std::f64::consts::TAU * m.freq;
            let decay = (-m.zeta * omega * t).exp();
            m.amplitude * decay * (omega * t + m.phase).sin()
        }).sum();

        let noise = self.rng.gen_range(-1.0..1.0_f64) * self.noise_sigma;

        60.0 + modal_contrib + fault_contrib + noise
    }

    /// Sample voltage magnitude (pu) — loosely correlated with freq deviation.
    pub fn sample_vmag(&mut self, freq: f64) -> f64 {
        let base_dev = (freq - 60.0) * (-0.5);
        let noise = self.rng.gen_range(-0.002..0.002_f64);
        (1.0 + base_dev + noise).clamp(0.85, 1.15)
    }

    /// Sample voltage angle — random slow drift.
    pub fn sample_vang(&mut self, t: f64) -> f64 {
        let drift = 0.5 * (0.01 * t).sin();
        let noise = self.rng.gen_range(-0.1..0.1_f64);
        drift + noise
    }

    /// Sample active power (MW).
    pub fn sample_p(&mut self) -> f64 {
        let base: f64 = self.rng.gen_range(100.0..800.0);
        base + self.rng.gen_range(-5.0..5.0_f64)
    }

    /// Sample reactive power (MVAR).
    pub fn sample_q(&mut self) -> f64 {
        self.rng.gen_range(-50.0..150.0_f64)
    }
}
