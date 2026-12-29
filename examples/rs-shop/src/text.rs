//! String helpers.

const STOPWORDS: &str = include_str!("stopwords.txt");

/// Turns a title into a URL slug, dropping the stop words.
pub fn slugify(s: &str) -> String {
    let skip: Vec<&str> = STOPWORDS.split_whitespace().collect();
    s.to_lowercase()
        .split_whitespace()
        .filter(|w| !skip.contains(w))
        .collect::<Vec<_>>()
        .join("-")
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_slugify() {
        assert_eq!(slugify("The Quick Brown Fox"), "quick-brown-fox");
    }
}
